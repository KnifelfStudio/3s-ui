package agent

import (
	"context"
	"errors"
	"strings"
)

// maxRounds 是一次提问里工具调用的轮数上限；用完之后再请求一次，要求只回答。
const maxRounds = 8

// ErrNotConfigured 表示还没配 API 地址与模型。
var ErrNotConfigured = errors.New("AI is not configured")

// Message 是对话里的一句话。历史由页面带来，只有用户与助手说的话，工具结果不回传。
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Event 是回答过程中的一件事。
type Event struct {
	Type   string `json:"type"` // start、step（开始查）、result（查到了）、answer
	ID     string `json:"id,omitempty"`
	Tool   string `json:"tool,omitempty"`
	Args   string `json:"args,omitempty"`
	Text   string `json:"text,omitempty"`   // result：实际发给模型的数据；answer：回答
	Failed bool   `json:"failed,omitempty"` // result：工具出错
}

// Chat 回答历史里最后一个问题，过程经 emit 逐步交出。返回 *InputError 或 ErrNotConfigured 时还没有 emit 过。
// emit 返回错误（读的一方走了）就停下。
func (s *Service) Chat(ctx context.Context, requestHost string, history []Message, emit func(Event) error) error {
	if len(history) == 0 || history[len(history)-1].Role != "user" {
		return &InputError{Msg: "the last message must come from the user"}
	}
	for _, m := range history {
		// system 与 tool 只能由这里写：页面带来的历史不能改写指令或伪造检查结果。
		if m.Role != "user" && m.Role != "assistant" || strings.TrimSpace(m.Content) == "" {
			return &InputError{Msg: "messages must be non-empty and from the user or the assistant"}
		}
	}
	st, err := s.Status(ctx)
	if err != nil {
		return err
	}
	if !st.Enabled {
		return ErrNotConfigured
	}
	apiKey, err := s.apiKey(ctx)
	if err != nil {
		return err
	}
	prompt := systemPrompt(s.cfg.Now(), s.cfg.Guide, s.cfg.DiagCopy)
	tools := newToolset(s.cfg.Panel, requestHost)
	if st.Memory {
		memory, err := s.get(ctx, keyMemory)
		if err != nil {
			return err
		}
		prompt += memoryPrompt(memory)
		tools.remember = s.remember
	}
	if err := emit(Event{Type: "start"}); err != nil {
		return err
	}
	messages := []any{Message{Role: "system", Content: prompt}}
	for _, m := range history {
		messages = append(messages, m)
	}
	for round := 0; ; round++ {
		final := round == maxRounds
		r, err := s.complete(ctx, st.BaseURL, apiKey, st.Model, messages, tools.defs(), final)
		if err != nil {
			return err
		}
		if len(r.Calls) == 0 || final {
			if strings.TrimSpace(r.Content) == "" {
				return &ModelError{Msg: "the model returned no answer"}
			}
			return emit(Event{Type: "answer", Text: r.Content})
		}
		messages = append(messages, r.raw)
		for _, c := range r.Calls {
			name, args := c.Function.Name, c.Function.Arguments
			if err := emit(Event{Type: "step", ID: c.ID, Tool: name, Args: args}); err != nil {
				return err
			}
			out, err := tools.run(ctx, name, args)
			failed := err != nil
			if failed {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				// 错误原文同样要打码；连打码都做不了时只说失败了。
				if out, err = tools.redact(ctx, err.Error()); err != nil {
					out = "the tool failed"
				}
			}
			if err := emit(Event{Type: "result", ID: c.ID, Tool: name, Text: out, Failed: failed}); err != nil {
				return err
			}
			messages = append(messages, map[string]string{"role": "tool", "tool_call_id": c.ID, "content": out})
		}
	}
}
