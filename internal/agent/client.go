package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// OpenAI 兼容的 Chat Completions，非流式：一种格式覆盖 OpenAI、DeepSeek、OpenRouter、本地模型与 Anthropic 的兼容端点。

const (
	maxReplyBytes = 4 << 20
	modelErrRunes = 300
)

// ModelError 是模型服务那边的问题（连不上、拒绝、回应看不懂），Msg 可以直接给用户看。
type ModelError struct{ Msg string }

func (e *ModelError) Error() string { return e.Msg }

type toolCall struct {
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// reply 是模型的一次回应。raw 是它那条消息的原文：下一轮原样带回去，各家自己的字段（思考内容等）才不会丢。
type reply struct {
	raw     json.RawMessage
	Content string     `json:"content"`
	Calls   []toolCall `json:"tool_calls"`
}

// complete 请求一次补全。tools 为空表示这次不给工具；final 为 true 时要求只回答、不再调工具。
func (s *Service) complete(ctx context.Context, baseURL, apiKey, model string, messages, tools []any, final bool) (reply, error) {
	request := map[string]any{"model": model, "messages": messages}
	if len(tools) > 0 {
		request["tools"] = tools
	}
	if final {
		request["tool_choice"] = "none"
	}
	body, err := json.Marshal(request)
	if err != nil {
		return reply{}, fmt.Errorf("encode model request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return reply{}, fmt.Errorf("build model request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	// 错误文字会显示在页面上：有的服务在拒绝时把收到的 Key 原样写回来。
	fail := func(format string, args ...any) (reply, error) {
		msg := fmt.Sprintf(format, args...)
		if apiKey != "" {
			msg = strings.ReplaceAll(msg, apiKey, "***")
		}
		if r := []rune(msg); len(r) > modelErrRunes {
			msg = string(r[:modelErrRunes])
		}
		return reply{}, &ModelError{Msg: msg}
	}
	const wrongAddress = "check the API address (it usually ends with /v1)"
	res, err := s.cfg.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return reply{}, ctx.Err()
		}
		return fail("cannot reach the model service: %v", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxReplyBytes))
	if err != nil {
		if ctx.Err() != nil {
			return reply{}, ctx.Err()
		}
		return fail("reading the model response: %v", err)
	}
	if res.StatusCode == http.StatusNotFound {
		return fail("model service returned 404: %s; %s, and the model name", errorMessage(data), wrongAddress)
	}
	if res.StatusCode/100 != 2 {
		return fail("model service returned %d: %s", res.StatusCode, errorMessage(data))
	}
	var parsed struct {
		Choices []struct {
			Message json.RawMessage `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil || len(parsed.Choices) == 0 {
		return fail("unexpected response from the model service; %s", wrongAddress)
	}
	out := reply{raw: parsed.Choices[0].Message}
	if err := json.Unmarshal(out.raw, &out); err != nil {
		return fail("unexpected message from the model service: %v", err)
	}
	return out, nil
}

// errorMessage 从错误响应里取出说明：{"error":{"message":…}}、{"error":"…"}，都不是就给正文。
func errorMessage(data []byte) string {
	var body struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(data, &body) == nil && body.Error != nil {
		var detail struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(body.Error, &detail) == nil && detail.Message != "" {
			return detail.Message
		}
		var text string
		if json.Unmarshal(body.Error, &text) == nil && text != "" {
			return text
		}
	}
	return strings.TrimSpace(string(data))
}
