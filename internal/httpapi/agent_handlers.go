package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/agent"
	"github.com/KnifelfStudio/cantabox/internal/auth"
)

// AgentService 是诊断助手的 AI 设置、记忆与对话，由 *agent.Service 实现。
type AgentService interface {
	Status(ctx context.Context) (agent.Status, error)
	Save(ctx context.Context, baseURL, model, apiKey string) error
	Clear(ctx context.Context) error
	SetMemoryEnabled(ctx context.Context, on bool) error
	Memory(ctx context.Context) (agent.Memory, error)
	SaveMemory(ctx context.Context, base, text string) (agent.Memory, error)
	Forget(ctx context.Context, entry string) error
	RestoreMemory(ctx context.Context) (agent.Memory, error)
	Chat(ctx context.Context, requestHost string, history []agent.Message, emit func(agent.Event) error) error
}

// chatTimeout 是一次提问的总期限：模型的每次请求另有超时，这里兜住多轮工具调用叠起来的情况。
const chatTimeout = 5 * time.Minute

type agentSettingsResponse struct {
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	// KeySet 只说有没有保存 API Key；它只写不读。
	KeySet  bool `json:"key_set"`
	Enabled bool `json:"enabled"`
	Memory  bool `json:"memory"`
}

type agentMemoryResponse struct {
	Text       string    `json:"text"`
	CanRestore bool      `json:"can_restore"`
	TidiedAt   time.Time `json:"tidied_at,omitzero"`
}

type agentErrorEvent struct {
	Type string `json:"type"` // 恒为 error
	Code string `json:"code"` // model_error、unavailable（面板在停下）或 internal
	Text string `json:"text"`
}

func (s *server) handleGetAgentSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	st, err := s.cfg.Agent.Status(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, agentSettingsResponse(st))
}

func (s *server) handlePutAgentSettings(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		BaseURL string `json:"base_url"`
		Model   string `json:"model"`
		APIKey  string `json:"api_key"` // 为空表示沿用已保存的
		Memory  *bool  `json:"memory"`  // 不带表示不动；只带它时不动接口设置
	}
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	if req.Memory == nil || req.BaseURL != "" || req.Model != "" || req.APIKey != "" {
		if err := s.cfg.Agent.Save(r.Context(), req.BaseURL, req.Model, req.APIKey); err != nil {
			s.writeError(w, r, err)
			return
		}
	}
	if req.Memory != nil {
		if err := s.cfg.Agent.SetMemoryEnabled(r.Context(), *req.Memory); err != nil {
			s.writeError(w, r, err)
			return
		}
	}
	s.handleGetAgentSettings(w, r, p)
}

func (s *server) handleDeleteAgentSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if err := s.cfg.Agent.Clear(r.Context()); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) writeMemory(w http.ResponseWriter, r *http.Request, m agent.Memory, err error) {
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, agentMemoryResponse(m))
}

func (s *server) handleGetAgentMemory(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	m, err := s.cfg.Agent.Memory(r.Context())
	s.writeMemory(w, r, m, err)
}

func (s *server) handlePutAgentMemory(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req struct {
		Base string `json:"base"` // 改之前读到的全文
		Text string `json:"text"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	m, err := s.cfg.Agent.SaveMemory(r.Context(), req.Base, req.Text)
	s.writeMemory(w, r, m, err)
}

func (s *server) handleDeleteAgentMemoryEntry(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req struct {
		Text string `json:"text"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	if err := s.cfg.Agent.Forget(r.Context(), req.Text); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleRestoreAgentMemory(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	m, err := s.cfg.Agent.RestoreMemory(r.Context())
	s.writeMemory(w, r, m, err)
}

// handleAgentChat 回答一个问题，过程以事件流返回。只认会话：它把面板的配置与日志发给第三方，并花管理员的钱。
func (s *server) handleAgentChat(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req struct {
		Messages []agent.Message `json:"messages"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), chatTimeout)
	defer cancel()
	err := s.streamAgent(w, logHeartbeat, func(emit func(agent.Event) error) error {
		return s.cfg.Agent.Chat(ctx, r.Host, req.Messages, emit)
	})
	if err != nil {
		s.writeError(w, r, err)
	}
}

// streamAgent 把 run 交出的事件写成 SSE。第一个事件之前的错误原样交还（响应头还没写，可以照常给状态码）；
// 之后的错误写成一个 error 事件。开流后每 heartbeat 发一行注释，免得代理在模型思考时把连接掐掉。
func (s *server) streamAgent(w http.ResponseWriter, heartbeat time.Duration, run func(emit func(agent.Event) error) error) error {
	rc := http.NewResponseController(w)
	var mu sync.Mutex // 事件与心跳从两个协程写
	write := func(text string) error {
		mu.Lock()
		defer mu.Unlock()
		_ = rc.SetWriteDeadline(time.Now().Add(logWriteTimeout)) // 不支持时忽略
		if _, err := io.WriteString(w, text); err != nil {
			return err
		}
		return rc.Flush()
	}
	var stop chan struct{} // 开流后非 nil
	var beating sync.WaitGroup
	send := func(v any) error {
		data, err := json.Marshal(v) // JSON 里没有换行，一个 data 字段就是一行
		if err != nil {
			return err
		}
		if stop == nil {
			h := w.Header()
			h.Set("Content-Type", "text/event-stream")
			h.Set("Cache-Control", "no-store")
			h.Set("X-Accel-Buffering", "no")
			w.WriteHeader(http.StatusOK)
			stop = make(chan struct{})
			beating.Go(func() {
				tick := time.NewTicker(heartbeat)
				defer tick.Stop()
				for {
					select {
					case <-stop:
						return
					case <-tick.C:
						if write(": ping\n\n") != nil {
							return
						}
					}
				}
			})
		}
		return write("data: " + string(data) + "\n\n")
	}
	err := run(func(e agent.Event) error { return send(e) })
	if stop == nil {
		return err
	}
	close(stop)
	beating.Wait()
	if err != nil {
		var model *agent.ModelError
		ev := agentErrorEvent{Type: "error", Code: "internal", Text: "internal error"}
		switch {
		case errors.As(err, &model):
			ev.Code, ev.Text = "model_error", model.Msg
		case errors.Is(err, context.DeadlineExceeded):
			ev.Code, ev.Text = "model_error", "the answer took too long"
		case errors.Is(err, context.Canceled): // 页面走了（这一行没人收），或面板在停下
			ev.Code, ev.Text = "unavailable", "the panel is shutting down"
		default:
			s.cfg.Log.Error("agent chat failed", "err", err)
		}
		_ = send(ev)
	}
	_ = rc.SetWriteDeadline(time.Time{}) // 连接会被下一个请求复用
	return nil
}
