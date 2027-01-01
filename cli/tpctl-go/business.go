package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Business extensions are a closed set of user-facing routes. No URL,
// arbitrary headers or methods are accepted from an agent's request file.
type businessOp struct {
	Name, Method, Path, Summary string
	Query, Required             []string
	Example                     string
	Write, Destructive          bool
}

func (op businessOp) command() *command {
	v1 := strings.HasPrefix(op.Path, "/api/v1/")
	c := &command{name: op.Name, method: op.Method, path: op.Path, summary: op.Summary,
		sideEffect: op.Write, noIdempotency: op.Write, communityAPI: v1, business: &op, confirm: op.Write || op.Destructive}
	if op.Name == "plugin.install" {
		c.noIdempotency = false
		c.headerOnlyKey = true
		c.optionalKey = true
	}
	if v1 {
		c.verdict = communityVerdict
		if strings.HasPrefix(op.Name, "plan.") {
			c.verdict = planVerdict(op.Name)
		}
	}
	for _, segment := range strings.Split(op.Path, "/") {
		if strings.HasPrefix(segment, ":") {
			c.args = append(c.args, segment[1:])
		}
	}
	for _, name := range op.Query {
		f := flagSpec{name: name, kind: "string"}
		if name == "page" {
			f.def = "1"
		}
		if name == "page_size" {
			f.def = "20"
		}
		c.flags = append(c.flags, f)
	}
	if op.Example != "" {
		c.flags = append(c.flags, flagSpec{name: "file", kind: "string", help: "JSON 请求体文件，- 表示标准输入"})
	}
	c.build = func(in *invocation) (any, map[string][]string, error) {
		q := queryOf(in, op.Query...)
		for _, k := range op.Query {
			if repeatedValue(op.Name, k) && len(in.values[k]) > 0 {
				q[k] = in.values[k]
			}
		}
		if op.Name == "records.batch-stats" && len(q["device_ids"]) != len(q["keys"]) {
			return nil, nil, fmt.Errorf("device_ids 与 keys 须逐项配对，查询同一设备的多个键时重复设备 ID")
		}
		for _, key := range requiredQuery(op.Name) {
			if strings.TrimSpace(in.last(key)) == "" {
				return nil, nil, fmt.Errorf("缺少查询参数 --%s", key)
			}
		}
		if op.Example == "" {
			return nil, q, nil
		}
		body := in.body
		if body == nil {
			var err error
			body, err = nativeJSONFile(in.last("file"))
			if err != nil {
				return nil, nil, err
			}
		}
		for _, k := range op.Required {
			if v, ok := body[k]; !ok || v == nil || v == "" || emptyArray(v) {
				return nil, nil, fmt.Errorf("缺少必填字段 %s", k)
			}
		}
		if !in.global.dryRun && op.Name == "user.create" && body["password"] == "{initialPassword}" {
			return nil, nil, fmt.Errorf("请通过受保护的标准输入提供实际初始密码")
		}
		if op.Name == "dashboard-market.retry" && (len(in.args) != 1 || body["installationId"] != in.args[0]) {
			return nil, nil, fmt.Errorf("installationId 必须与路径 ID 一致")
		}
		if op.Name == "node-red.uninstall" && body["keepData"] != true {
			return nil, nil, fmt.Errorf("卸载须保留数据，keepData 必须为 true")
		}
		if op.Name == "user.update" {
			for k := range body {
				if strings.EqualFold(k, "password") {
					return nil, nil, fmt.Errorf("user.update 不接受密码字段")
				}
			}
		}
		return body, q, nil
	}
	return c
}

func repeatedValue(name, key string) bool {
	return name == "records.batch-stats" && (key == "device_ids" || key == "keys") || name == "records.telemetry-keys" && key == "keys"
}

func requiredQuery(path string) []string {
	switch path {
	case "records.batch-stats":
		return []string{"device_ids", "keys", "time_type", "aggregate_method"}
	case "records.telemetry-keys":
		return []string{"device_id", "keys"}
	case "records.history":
		return []string{"device_id", "key", "start_time", "end_time"}
	case "records.stats":
		return []string{"device_id", "key", "time_range", "aggregate_window"}
	case "script.list", "topic.list":
		return []string{"device_config_id"}
	case "service.info":
		return []string{"service_identifier"}
	case "instance.form":
		return []string{"service_plugin_id"}
	case "algorithm.bindings":
		return []string{"scope", "scope_id"}
	case "algorithm.logs":
		return []string{"device_id"}
	case "dashboard-market.operation", "dashboard-market.publication-receipt":
		return []string{"operationKey"}
	case "user.roles":
		return []string{"user_id"}
	case "role.permissions":
		return []string{"role_id"}
	}
	return nil
}

func businessDetails(c *command, data map[string]any, mode string) {
	op := c.business
	if op == nil {
		return
	}
	if c.optionalKey {
		data["idempotency"] = "optional_header"
	}
	if op.Example == "" {
		return
	}
	data["example_body"] = json.RawMessage(op.Example)
	if mode == "schema" {
		schema := map[string]any{"type": "object"}
		if len(op.Required) > 0 {
			schema["required"] = op.Required
		}
		data["body_schema"] = schema
		data["body_schema_status"] = "partial"
	}
}

// Secondary tokens must be explicitly bound to the origin for this operation.
func secondaryToken(c *client, name string) error {
	var key string
	switch name {
	case "dashboard-market.publication-receipt":
		key = "TPCTL_MARKET_TOKEN"
	case "dashboard-market.analyze", "dashboard-market.publish", "dashboard-template.instantiate":
		key = "TPCTL_THINGSVIS_TOKEN"
	default:
		return nil
	}
	if os.Getenv("TPCTL_AUX_BASE_URL") != c.baseURL || os.Getenv(key) == "" {
		return fmt.Errorf("请将 TPCTL_AUX_BASE_URL 设为当前服务地址并通过 %s 提供独立令牌", key)
	}
	if key == "TPCTL_MARKET_TOKEN" {
		c.marketToken = os.Getenv(key)
	} else if name == "dashboard-template.instantiate" {
		c.visBearer = os.Getenv(key)
	} else {
		c.visToken = os.Getenv(key)
	}
	return nil
}

func emptyArray(v any) bool { a, ok := v.([]any); return ok && len(a) == 0 }

func redactBusiness(raw []byte, secrets ...string) []byte {
	if len(raw) == 0 {
		return raw
	}
	var obj any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if dec.Decode(&obj) != nil {
		return nil
	}
	scrub := func(v string) string {
		for _, sec := range secrets {
			if sec != "" {
				v = strings.ReplaceAll(v, sec, "[REDACTED]")
			}
		}
		return v
	}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for idx, i := range x {
				if value, ok := i.(string); ok {
					x[idx] = scrub(value)
				} else {
					walk(i)
				}
			}
		case map[string]any:
			for k, v := range x {
				key := strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(k))
				if strings.Contains(key, "password") || strings.Contains(key, "secret") || strings.HasSuffix(key, "token") || strings.HasSuffix(key, "apikey") || strings.HasSuffix(key, "privatekey") || key == "authorization" || key == "cookie" || key == "credentials" || key == "voucher" {
					x[k] = "[REDACTED]"
				} else {
					if value, ok := v.(string); ok {
						x[k] = scrub(value)
					} else {
						walk(v)
					}
				}
			}
		}
	}
	walk(obj)
	out, _ := json.Marshal(obj)
	return out
}
