package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/knifelf/3s-ui/internal/store"
)

// MaxTemplateBytes 是基础模板的大小上限（按字节）：它只放几项通用配置，上限只是不让误贴进来的大文件进库、再进每一份配置。
// 取 32 KiB 而不是更大：JSON 请求体的上限是 64 KiB（httpapi.maxBodyBytes），引号与换行转义之后文本会变长，留出一倍的余量。
const MaxTemplateBytes = 32 << 10

// managedKeys 是模板里不许出现的顶层键：它们整个由入站、出站页面生成，模板里写了也一定被盖掉，不如保存时就说清楚。
// 其余面板可能生成的键（dns.servers、route.rules、log.level……）是否被盖掉取决于面板此刻有没有生成它们，所以不在这里逐个拒绝。
var managedKeys = []string{"inbounds", "outbounds", "endpoints"}

// CheckTemplate 检查 text 能不能当基础模板：去掉首尾空白后为空（没有模板）或是一个不大的 JSON 对象，且没有面板独占的顶层键。
// 它只看形状；合并后的配置是否被 sing-box 接受由 Apply 里的 sing-box check 判断。
func CheckTemplate(text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if len(text) > MaxTemplateBytes {
		return invalid("the template is too large: at most %d KiB", MaxTemplateBytes>>10)
	}
	obj, err := parseTemplate(text)
	if err != nil {
		return invalid("the template %v", err)
	}
	for _, k := range managedKeys {
		if _, ok := obj[k]; ok {
			return invalid("the template cannot set %q: it is generated from the panel's inbound and outbound pages", k)
		}
	}
	return nil
}

// BaseTemplate 读出设置里的基础模板（去掉首尾空白）；没有设置时是空串，即没有模板。
func BaseTemplate(ctx context.Context, q store.Querier) (string, error) {
	v, err := store.NewSettings(q).Get(ctx, SettingBaseTemplate)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(v), nil
}

// parseTemplate 把模板解码成对象。数字按原文保留（UseNumber），否则超过 2^53 的整数会在合并时失精度。
func parseTemplate(text string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("is not valid JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("is not valid JSON: unexpected data after the object")
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("must be a JSON object")
	}
	return obj, nil
}

// mergeTemplate 把面板生成的配置 doc 盖在模板 tmpl 上：两边都是对象就按键递归合并，其余情况（数组、标量、类型对不上）
// 以面板的值为准，面板没写的键保留模板的值。模板是空对象时原样返回 doc，没用模板的配置因此逐字节不变。
// 输出是缩进的 JSON，键按字母排（map 的序列化顺序），相同输入得到相同字节，Apply 不会白白重启核心。
func mergeTemplate(tmpl string, doc []byte) ([]byte, error) {
	base, err := parseTemplate(tmpl)
	if err != nil {
		return nil, err
	}
	if len(base) == 0 {
		return doc, nil
	}
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	var top map[string]any
	if err := dec.Decode(&top); err != nil {
		return nil, fmt.Errorf("decode the generated config: %w", err)
	}
	out, err := json.MarshalIndent(overlay(base, top), "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal the merged config: %w", err)
	}
	return append(out, '\n'), nil
}

// overlay 把 top 盖在 base 上并返回 base（base 是本次解码出来的，不与别处共享）。
func overlay(base, top map[string]any) map[string]any {
	for k, v := range top {
		if b, ok := base[k].(map[string]any); ok {
			if t, ok := v.(map[string]any); ok {
				v = overlay(b, t)
			}
		}
		base[k] = v
	}
	return base
}
