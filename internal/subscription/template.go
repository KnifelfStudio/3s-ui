package subscription

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"go.yaml.in/yaml/v3"
)

// MaxTemplateBytes 是订阅模板的上限：JSON 请求体上限 64 KiB，引号与换行转义后文本会变长，留出一倍余量。
const MaxTemplateBytes = 32 << 10

// templateFormats 是有模板的格式：v2ray 订阅只有节点链接，没有可以合并的配置。
var templateFormats = []format{formatSingBox, formatClash}

// parseTemplate 把模板解码成顶层对象：sing-box 是 JSON，Clash 是 YAML。数字按原文保留（JSON 用 UseNumber），
// 否则超过 2^53 的整数在合并时会失精度。
func parseTemplate(f format, text string) (map[string]any, error) {
	var v any
	if f == formatClash {
		if err := yaml.Unmarshal([]byte(text), &v); err != nil {
			return nil, fmt.Errorf("is not valid YAML: %w", err)
		}
	} else {
		dec := json.NewDecoder(strings.NewReader(text))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil {
			return nil, fmt.Errorf("is not valid JSON: %w", err)
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			return nil, errors.New("is not valid JSON: unexpected data after the object")
		}
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("must be an object (key: value pairs at the top level)")
	}
	return obj, nil
}

// checkTemplate 检查 text 能不能当 f 格式的模板：空（没有模板），或不大的对象。合并后客户端是否接受由客户端判断，面板不运行它。
func checkTemplate(f format, text string) error {
	if text == "" {
		return nil
	}
	if len(text) > MaxTemplateBytes {
		return &InputError{Msg: fmt.Sprintf("the template is too large: at most %d KiB", MaxTemplateBytes>>10)}
	}
	if _, err := parseTemplate(f, text); err != nil {
		return &InputError{Msg: "the template " + err.Error()}
	}
	return nil
}

// applyTemplate 把渲染好的订阅 body 与模板合并（见 mergeValue），重新编码。模板为空时原样返回 body，没用模板的订阅逐字节不变。
// 合并后的键按字母排（map 的序列化顺序），相同输入得到相同字节。
func applyTemplate(f format, tmpl string, body []byte) ([]byte, error) {
	if tmpl == "" {
		return body, nil
	}
	base, err := parseTemplate(f, tmpl)
	if err != nil {
		return nil, fmt.Errorf("subscription template: %w", err)
	}
	gen, err := parseTemplate(f, string(body))
	if err != nil {
		return nil, fmt.Errorf("decode the rendered subscription: %w", err)
	}
	merged := mergeValue(base, gen)
	if f == formatClash {
		var buf bytes.Buffer
		enc := yaml.NewEncoder(&buf)
		enc.SetIndent(2)
		if err := enc.Encode(merged); err != nil {
			return nil, fmt.Errorf("encode the merged subscription: %w", err)
		}
		return buf.Bytes(), nil
	}
	return json.MarshalIndent(merged, "", "  ")
}

// mergeValue 合并模板 t 与面板生成的 g：两边都是对象就按键递归合并；两边都是列表就接起来，模板的在前
// （模板可以加入站、出站、DNS 服务器、规则，排在前面的规则优先）；其余情况（标量、类型对不上）以模板为准，
// 管理员可以改掉面板的缺省值（端口、模式、兜底出站……）。面板生成的节点、代理组与规则都在列表里，所以不会被模板盖掉。
func mergeValue(t, g any) any {
	switch tv := t.(type) {
	case map[string]any:
		gv, ok := g.(map[string]any)
		if !ok {
			return t
		}
		for k, v := range gv {
			if old, ok := tv[k]; ok {
				v = mergeValue(old, v)
			}
			tv[k] = v
		}
		return tv
	case []any:
		if gv, ok := g.([]any); ok {
			return append(tv, gv...)
		}
	}
	return t
}
