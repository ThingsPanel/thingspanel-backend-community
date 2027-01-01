package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
)

// ThingsPanel/thingspanel-mcp Community v1.4.11, Apache-2.0 (MCP-LICENSE).
//
//go:embed encore_manifest.json
var manifestJSON []byte

type mcpOperation struct {
	CLIName     string   `json:"cli_name"`
	Fields      []string `json:"body_fields"`
	Tool        string   `json:"tool_name"`
	Method      string   `json:"method"`
	Path        string   `json:"path"`
	Params      []string `json:"path_parameters"`
	Query       []string `json:"query_parameters"`
	Body        bool     `json:"body_required"`
	Enabled     bool     `json:"enabled"`
	Write       bool     `json:"write"`
	Destructive bool     `json:"destructive"`
	Key         bool     `json:"requires_idempotency"`
	Location    string   `json:"idempotency_location"`
	Match       bool     `json:"requires_if_match"`
	Summary     string   `json:"summary"`
	Sensitive   bool     `json:"sensitive_response"`
}

var mcpCatalog = sync.OnceValue(func() map[string]*mcpOperation {
	var doc struct {
		Operations []*mcpOperation `json:"operations"`
	}
	if err := json.Unmarshal(manifestJSON, &doc); err != nil {
		panic(err)
	}
	out := map[string]*mcpOperation{}
	for _, op := range doc.Operations {
		out[op.Tool] = op
	}
	return out
})

func routeKey(method, path string) string {
	p := strings.Split(path, "/")
	for i, v := range p {
		if strings.HasPrefix(v, ":") {
			p[i] = ":"
		}
	}
	return method + " " + strings.Join(p, "/")
}

var focusedTools = map[string]string{
	"list_devices": "device.list", "get_device_detail": "device.get", "check_device_status": "device.runtime",
	"encore_list_devices": "device.list", "encore_get_device": "device.get", "encore_get_device_runtime_state": "device.runtime", "encore_list_device_readings": "device.readings",
	"encore_list_thing_models": "thingmodels.list", "encore_get_thing_model": "thingmodels.get", "encore_list_thing_model_versions": "thingmodels.versions", "encore_get_thing_model_version": "thingmodels.version", "encore_get_thing_model_resources": "thingmodels.resources",
	"send_native_device_command": "device.execute", "get_native_command_receipt": "device.command", "list_native_command_receipts": "device.commands",
	"encore_upload_template_image": "asset.upload", "encore_download_metadata_artifact": "artifact.download",
}

func registerBusiness(cs commandsList) commandsList {
	extras := append(marketOps(), dashboardOps()...)
	extras = append(extras, accessOps()...)
	extras = append(extras, communityBusinessOps()...)
	for _, op := range extras {
		cs = append(cs, op.command())
	}
	byRoute := map[string]*mcpOperation{}
	for _, op := range mcpCatalog() {
		byRoute[routeKey(op.Method, op.Path)] = op
	}
	registered := map[string]bool{}
	for _, c := range cs {
		registered[c.name] = true
		c.mcp = byRoute[routeKey(c.method, c.path)]
	}
	for _, op := range mcpCatalog() {
		name := op.CLIName
		if registered[name] {
			continue
		}
		if name == "" {
			name = extensionName(op.Tool)
		}
		if name == "" {
			continue
		}
		spec := businessOp{Name: name, Method: op.Method, Path: op.Path, Summary: op.Summary, Write: op.Write, Destructive: op.Destructive, Query: op.Query}
		spec.Required, spec.Example = extensionBody(name)
		if op.CLIName != "" && op.Body {
			fields := map[string]string{}
			for _, field := range op.Fields {
				fields[field] = "{" + field + "}"
			}
			example, _ := json.Marshal(fields)
			spec.Example = string(example)
		}
		c := spec.command()
		if op.CLIName != "" {
			c.noIdempotency = !op.Key
			c.headerOnlyKey = op.Location == "header"
		}
		c.mcp = op
		cs = append(cs, c)
	}
	for _, c := range cs {
		if c.confirm {
			c.flags = append(c.flags, confirmationFlag)
		}
	}
	return cs
}

var confirmationFlag = flagSpec{name: "confirm", kind: "bool", help: "已核对本次操作范围并获授权；预演无需提供"}

func extensionName(tool string) string {
	suffix := strings.TrimPrefix(tool, "encore_")
	switch {
	case strings.HasPrefix(suffix, "northbound_"):
		return "northbound." + strings.ReplaceAll(strings.TrimPrefix(suffix, "northbound_"), "_", "-")
	case strings.HasPrefix(suffix, "schedule_"):
		return "schedule." + strings.TrimPrefix(suffix, "schedule_")
	}
	return map[string]string{"automation_events": "automation.events", "alarm_reconcile": "alarms.reconcile", "rule_blueprint": "rules.blueprint", "blueprint_upgrade": "blueprints.upgrade"}[suffix]
}

func extensionBody(name string) ([]string, string) {
	switch name {
	case "schedule.create", "schedule.update":
		return []string{"rule_id", "kind"}, `{"rule_id":"{ruleID}","kind":"cron","cron":"0 9 * * *","timezone":"Asia/Shanghai","enabled":false}`
	case "schedule.enabled":
		return []string{"enabled"}, `{"enabled":false}`
	case "schedule.preview":
		return []string{"kind"}, `{"kind":"cron","cron":"0 9 * * *","timezone":"Asia/Shanghai","count":3}`
	case "blueprints.upgrade":
		return []string{"version", "dry_run"}, `{"version":2,"values":{},"dry_run":true}`
	case "northbound.connection-create":
		return []string{"name", "connectorId", "config"}, `{"name":"机房数据转发","connectorId":"{connectorID}","config":{}}`
	case "northbound.connection-update":
		return []string{"name", "connectorId", "config", "expectedRevision"}, `{"name":"机房数据转发","connectorId":"{connectorID}","config":{},"expectedRevision":1}`
	case "northbound.connection-test", "northbound.pipeline-test-send":
		return nil, "{}"
	case "northbound.pipeline-create":
		return []string{"name", "connectionId", "filter", "transform"}, `{"name":"机房遥测","connectionId":"{connectionID}","filter":{},"transform":{}}`
	case "northbound.pipeline-update":
		return []string{"name", "connectionId", "filter", "transform", "expectedRevision"}, `{"name":"机房遥测","connectionId":"{connectionID}","filter":{},"transform":{},"expectedRevision":1}`
	case "northbound.pipeline-preview":
		return []string{"sample"}, `{"sample":{"eventId":"{eventID}","eventType":"telemetry"}}`
	case "northbound.delivery-replay":
		return []string{"reason"}, `{"reason":"修复目标连接后重试","acknowledgeRisk":false}`
	}
	return nil, ""
}

// invoke uses CLI arguments but the published tool's stricter write contract.
// Explicit actions are necessary where one method represents opposite intents.
func resolveTool(cs commandsList, name string) (*command, error) {
	if strings.HasPrefix(name, "community_") {
		for _, c := range cs {
			if c.business != nil && c.communityAPI && communityTool(c.name) == name {
				return c, nil
			}
		}
	}
	if target, ok := focusedTools[name]; ok {
		return cs.find(target), nil
	}
	op, ok := mcpCatalog()[name]
	if !ok {
		return nil, fmt.Errorf("未注册的 MCP 工具 %q", name)
	}
	if name == "encore_rule_enable" {
		return nil, fmt.Errorf("请明确选择 rules.enable 或 rules.disable")
	}
	for _, c := range cs {
		if !c.legacy && !strings.HasPrefix(c.name, "native-") && c.mcp == op {
			return c, nil
		}
	}
	return nil, fmt.Errorf("工具没有可用的 CLI 命令")
}

func invokeCommand(cs commandsList, args []string) (*command, []string, error) {
	if len(args) < 2 {
		return nil, nil, fmt.Errorf("用法: tpctl invoke TOOL [CLI 参数]")
	}
	name := args[1]
	rest := args[2:]
	var original *command
	var err error
	if name == "encore_rule_enable" {
		if len(rest) < 1 || (rest[0] != "enable" && rest[0] != "disable") {
			return nil, nil, fmt.Errorf("需要显式指定 enable 或 disable")
		}
		original = cs.find("rules." + rest[0])
		rest = rest[1:]
	} else {
		original, err = resolveTool(cs, name)
		if err != nil {
			return nil, nil, err
		}
	}
	c := *original
	c.invoked = true
	if (c.sideEffect || c.downloadFile) && !c.confirm {
		c.confirm = true
		c.flags = append(append([]flagSpec{}, c.flags...), confirmationFlag)
	}
	if _, focused := focusedTools[name]; !focused && len(rest) > 0 && (rest[0] == "--arguments" || strings.HasPrefix(rest[0], "--arguments=")) {
		c.flags = []flagSpec{{name: "arguments", kind: "string", help: "MCP JSON 文件或 -"}}
		if c.confirm {
			c.flags = append(c.flags, confirmationFlag)
		}
	}
	if c.mcp != nil {
		c.noIdempotency = !c.mcp.Key
		c.headerOnlyKey = c.mcp.Location == "header"
	}
	return &c, rest, nil
}

func validateBusiness(in *invocation) error {
	c, g := in.cmd, in.global
	if c.business == nil && !c.invoked {
		return nil
	}
	if !validNativeBaseURL(g.baseURL) {
		return fmt.Errorf("请使用 HTTPS 或本机回环地址")
	}
	if g.tenant != "" {
		return fmt.Errorf("该命令按登录身份确定租户，请勿覆盖租户")
	}
	if c.confirm && !g.dryRun && !in.boolean("confirm") {
		return fmt.Errorf("操作需要授权，请先 --dry-run 核对，再显式传入 --confirm")
	}
	if c.mcp != nil && (c.invoked || c.mcp.CLIName != "") && c.mcp.Key && !validNativeIdempotencyKey(g.idempotencyKey) {
		return fmt.Errorf("该 MCP 工具需要显式 --idempotency-key")
	}
	if c.optionalKey && g.idempotencyKey != "" && !validNativeIdempotencyKey(g.idempotencyKey) {
		return fmt.Errorf("无效幂等键")
	}
	if c.mcp != nil && !c.mcp.Enabled && !g.dryRun && os.Getenv("THINGSPANEL_ENABLE_NORTHBOUND") != "1" {
		return fmt.Errorf("北向服务默认关闭，核实部署后设置 THINGSPANEL_ENABLE_NORTHBOUND=1")
	}
	return nil
}

func communityTool(name string) string {
	return "community_" + strings.NewReplacer(".", "_", "-", "_").Replace(name)
}

// The Python package vendors this export; it never shells out to tpctl at run time.
func exportCommunity(cs commandsList) map[string]any {
	rows := []map[string]any{}
	for _, c := range cs {
		op := c.business
		if op == nil || !c.communityAPI {
			continue
		}
		row := map[string]any{
			"tool_name": communityTool(c.name), "cli_name": c.name, "method": c.method, "path": c.path, "summary": c.summary,
			"path_parameters": append([]string{}, c.args...), "query_parameters": append([]string{}, op.Query...),
			"required_query": append([]string{}, requiredQuery(c.name)...), "required_fields": append([]string{}, op.Required...),
			"body_required": op.Example != "", "write": op.Write, "destructive": op.Destructive,
		}
		if op.Example != "" {
			row["example_body"] = json.RawMessage(op.Example)
		}
		rows = append(rows, row)
	}
	return map[string]any{"schema_version": 1, "operations": rows,
		"source_commit": "a41a235e060e7d495f58ab484f836addc94a8fe0",
		"source_ref":    "v1.4.11:community-api/community/routes.go"}
}
