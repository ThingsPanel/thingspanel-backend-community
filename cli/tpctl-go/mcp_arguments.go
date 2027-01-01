package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
)

// Only fixed manifest tools accept MCP JSON. A document cannot opt in to
// writes, select credentials, change the origin, or supply local file paths.
func loadMCPArguments(in *invocation, g *globalFlags) error {
	c := in.cmd
	if !c.invoked || !in.has("arguments") {
		return nil
	}
	if len(in.args) != 0 || len(in.values["arguments"]) != 1 {
		return fmt.Errorf("--arguments 不能与位置参数混用")
	}
	doc, err := nativeJSONFile(in.last("arguments"))
	if err != nil {
		return err
	}
	for key := range doc {
		switch key {
		case "path_params", "query", "body":
		case "confirmed":
			if _, ok := doc[key].(bool); !ok {
				return fmt.Errorf("confirmed 必须是布尔值")
			}
			if doc[key] == false && in.boolean("confirm") {
				return fmt.Errorf("confirmed 与 --confirm 冲突")
			}
		case "profile":
			if doc[key] != "default" {
				return fmt.Errorf("只接受 default，使用 context 选择环境")
			}
		case "if_match":
			etag, ok := doc[key].(string)
			if !ok || !c.requireIfMatch || etag == "" {
				return fmt.Errorf("if_match 不适用或格式无效")
			}
			in.values["if-match"] = []string{etag}
		case "idempotency_key":
			key, ok := doc[key].(string)
			if !ok || !validNativeIdempotencyKey(key) || (g.idempotencyKey != "" && g.idempotencyKey != key) {
				return fmt.Errorf("幂等键无效或冲突")
			}
			g.idempotencyKey = key
		default:
			return fmt.Errorf("MCP 参数包含不支持的字段")
		}
	}
	params, ok := doc["path_params"].(map[string]any)
	if (!ok && doc["path_params"] != nil) || len(params) != len(c.args) {
		return fmt.Errorf("path_params 与工具路径不匹配")
	}
	keys := c.args
	allowed := []string{}
	bodyRequired := false
	if c.mcp != nil {
		keys = c.mcp.Params
		allowed = c.mcp.Query
		bodyRequired = c.mcp.Body
	} else {
		allowed = c.business.Query
		bodyRequired = c.business.Example != ""
	}
	for _, key := range keys {
		var id string
		switch v := params[key].(type) {
		case string:
			id = v
		case json.Number:
			id = v.String()
		default:
			return fmt.Errorf("缺少有效路径参数 %s", key)
		}
		in.args = append(in.args, id)
	}
	query, ok := doc["query"].(map[string]any)
	if !ok && doc["query"] != nil {
		return fmt.Errorf("query 必须是对象")
	}
	q := map[string][]string{}
	for k, v := range query {
		if !slices.Contains(allowed, k) {
			return fmt.Errorf("工具未声明此查询参数")
		}
		var value string
		switch item := v.(type) {
		case []any:
			if !repeatedValue(c.name, k) || len(item) == 0 {
				return fmt.Errorf("该参数不接受此数组")
			}
			for _, e := range item {
				text, ok := e.(string)
				if !ok || text == "" {
					return fmt.Errorf("查询数组须为非空字符串列表")
				}
				q[k] = append(q[k], text)
			}
			continue
		case string:
			value = item
		case bool:
			value = strconv.FormatBool(item)
		case json.Number:
			value = item.String()
		default:
			return fmt.Errorf("查询参数需要标量")
		}
		q[k] = []string{value}
	}
	body, ok := doc["body"].(map[string]any)
	if !ok && (bodyRequired || doc["body"] != nil) {
		return fmt.Errorf("body 必须是 JSON 对象")
	}
	if ok && !bodyRequired && c.name != "rules.delete" && c.name != "bindings.reconcile" {
		return fmt.Errorf("工具不接受请求体")
	}
	if c.name == "rules.enable" || c.name == "rules.disable" {
		if body["enabled"] != (c.name == "rules.enable") {
			return fmt.Errorf("enabled 与选择的动作不一致")
		}
	}
	if c.business != nil {
		for _, name := range allowed {
			if v, ok := q[name]; ok {
				in.values[name] = v
			} else if name == "page" {
				in.values[name] = []string{"1"}
			} else if name == "page_size" {
				in.values[name] = []string{"20"}
			}
		}
		in.body = body
		return nil
	}
	c.build = func(*invocation) (any, map[string][]string, error) {
		if body == nil {
			return nil, q, nil
		}
		return body, q, nil
	}
	return nil
}
