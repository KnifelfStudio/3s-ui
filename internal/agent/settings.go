package agent

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/KnifelfStudio/cantabox/internal/store"
)

const (
	keyBaseURL = "agent.base_url"
	keyModel   = "agent.model"
	keyAPIKey  = "agent.api_key" // 密文的 base64

	sealContext = "agent" // 加密时绑定的上下文：别处的密文挪过来打不开
)

// Status 是当前的 AI 设置。API Key 只写不读，这里只说有没有。
type Status struct {
	BaseURL, Model string
	KeySet         bool
	Enabled        bool // 地址与模型都有
	Memory         bool // 记忆开着
}

func (s *Service) get(ctx context.Context, key string) (string, error) {
	v, err := s.cfg.Store.Get(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return v, err
}

// Status 读出当前设置。
func (s *Service) Status(ctx context.Context) (Status, error) {
	var st Status
	var sealed, memory string
	var err error
	for _, f := range []struct {
		key string
		dst *string
	}{{keyBaseURL, &st.BaseURL}, {keyModel, &st.Model}, {keyAPIKey, &sealed}, {keyMemoryEnabled, &memory}} {
		if *f.dst, err = s.get(ctx, f.key); err != nil {
			return Status{}, err
		}
	}
	st.KeySet = sealed != ""
	st.Enabled = st.BaseURL != "" && st.Model != ""
	st.Memory = memory == "1"
	return st, nil
}

// apiKey 解出 API Key；没配时是空串。
func (s *Service) apiKey(ctx context.Context) (string, error) {
	enc, err := s.get(ctx, keyAPIKey)
	if err != nil || enc == "" {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", fmt.Errorf("agent api key: %w", err)
	}
	plain, err := s.cfg.Secrets.Open(raw, []byte(sealContext))
	if err != nil {
		return "", fmt.Errorf("agent api key: %w", err)
	}
	return string(plain), nil
}

// Save 保存设置。apiKey 为空表示沿用已保存的（只写不读，前端没法回填）；换了地址时不许沿用：
// 否则改一下地址就能让面板把 Key 交给别的主机。
func (s *Service) Save(ctx context.Context, baseURL, model, apiKey string) error {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	model, apiKey = strings.TrimSpace(model), strings.TrimSpace(apiKey)
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return &InputError{Msg: "API address must be an http(s) URL such as https://api.openai.com/v1"}
	}
	if model == "" {
		return &InputError{Msg: "model is required"}
	}
	old, err := s.Status(ctx)
	if err != nil {
		return err
	}
	var sealed string
	if apiKey != "" {
		b, err := s.cfg.Secrets.Seal([]byte(apiKey), []byte(sealContext))
		if err != nil {
			return fmt.Errorf("seal agent api key: %w", err)
		}
		sealed = base64.StdEncoding.EncodeToString(b)
	} else if old.KeySet && old.BaseURL != baseURL {
		return &InputError{Msg: "API key is required when the API address changes"}
	}
	// 先清掉地址、最后写它：中途失败只会停在"没配置"，不会出现 Key 配着别的地址。
	writes := [][2]string{{keyBaseURL, ""}, {keyModel, model}}
	if sealed != "" {
		writes = append(writes, [2]string{keyAPIKey, sealed})
	}
	return s.set(ctx, append(writes, [2]string{keyBaseURL, baseURL}))
}

// Clear 删掉设置，连同 API Key。
func (s *Service) Clear(ctx context.Context) error {
	return s.set(ctx, [][2]string{{keyBaseURL, ""}, {keyAPIKey, ""}, {keyModel, ""}})
}

func (s *Service) set(ctx context.Context, kv [][2]string) error {
	for _, w := range kv {
		if err := s.cfg.Store.Set(ctx, w[0], w[1]); err != nil {
			return fmt.Errorf("save agent settings: %w", err)
		}
	}
	return nil
}
