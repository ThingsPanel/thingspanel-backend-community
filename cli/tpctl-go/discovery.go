package main

import (
	"encoding/json"
	"io"
	"sort"
	"strings"
)

// Discovery is entirely offline. Registration is not proof of deployment or permission.
type discoveryEntry struct {
	MCPTools    []string `json:"mcp_tools,omitempty"`
	Optional    bool     `json:"optional,omitempty"`
	Confirm     bool     `json:"requires_confirmation,omitempty"`
	Destructive bool     `json:"destructive,omitempty"`
	Name        string   `json:"name"`
	Summary     string   `json:"summary"`
	Method      string   `json:"method"`
	Path        string   `json:"path"`
	GatewayPath string   `json:"gateway_path"`
	SideEffect  bool     `json:"side_effect"`
	Legacy      bool     `json:"legacy"`
	Aliases     []string `json:"aliases,omitempty"`
	Keywords    []string `json:"keywords,omitempty"`
}

func discoveryCatalog(cs commandsList) []discoveryEntry {
	rows := []discoveryEntry{}
	aliases := map[string][]string{}
	for _, c := range cs {
		k := c.method + " " + c.path
		if c.legacy || strings.HasPrefix(c.name, "native-") {
			aliases[k] = append(aliases[k], c.name)
			continue
		}
		e := &discoveryEntry{Name: c.name, Summary: c.summary, Method: c.method, Path: c.path, SideEffect: c.sideEffect, Legacy: c.communityAPI && c.business == nil, Confirm: c.confirm}
		if c.business != nil {
			e.Destructive = c.business.Destructive
			if c.communityAPI {
				e.MCPTools = []string{communityTool(c.name)}
			}
		}
		if c.mcp != nil {
			e.MCPTools = append(e.MCPTools, c.mcp.Tool)
			e.Optional = !c.mcp.Enabled
			e.Destructive = c.mcp.Destructive
		}
		for tool, target := range focusedTools {
			if target == c.name {
				e.MCPTools = append(e.MCPTools, tool)
			}
		}
		sort.Strings(e.MCPTools)
		switch c.name {
		case "device.diagnostics", "device.runtime", "device.history":
			e.Keywords = []string{"设备离线", "故障排查", "offline"}
		case "device.create", "template.list", "template.create":
			e.Keywords = []string{"Modbus", "接入", "机房环境监测"}
		case "device.readings":
			e.Keywords = []string{"Modbus", "遥测", "实时数据", "历史数据", "温湿度", "telemetry"}
		}
		if macGateway() && notificationRoute(c.path) {
			e.Optional = true
			e.Summary += "（Mac 原生包未部署通知服务）"
		}
		e.GatewayPath = c.path
		if needsCorePrefix(c.path) {
			e.GatewayPath = "/automation-core" + c.path
		}
		rows = append(rows, *e)
	}
	for i, e := range rows {
		if e.Name != "rules.enable" && e.Name != "rules.disable" {
			rows[i].Aliases = aliases[e.Method+" "+e.Path]
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows
}

func runDiscovery(args []string, stdout, stderr io.Writer) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	mode := args[0]
	if mode == "capabilities" && len(args) == 2 && args[1] == "--export-community" {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(exportCommunity(commands())); err != nil {
			return exitError, true
		}
		return exitOK, true
	}
	switch mode {
	case "capabilities", "search", "schema", "examples":
	default:
		return 0, false
	}
	words := []string{}
	for _, arg := range args[1:] {
		if arg != "--json" {
			words = append(words, arg)
		}
	}
	query := strings.TrimSpace(strings.Join(words, " "))
	reply := func(data any) (int, bool) {
		if err := json.NewEncoder(stdout).Encode(map[string]any{"ok": true, "command": mode, "data": data}); err != nil {
			return exitError, true
		}
		return exitOK, true
	}
	fail := func(msg string) (int, bool) {
		writeError(stdout, stderr, globalFlags{}, mode, "", &apiError{Code: "usage", Message: msg, ExitCode: exitUsage})
		return exitUsage, true
	}
	cs := commands()
	rows := discoveryCatalog(cs)
	workflows := []discoveryEntry{}
	for _, step := range []string{"init", "plan", "apply", "verify", "arm", "rollback", "events"} {
		name := "room." + step
		write := step == "apply" || step == "arm" || step == "rollback"
		note := map[string]string{"arm": " 预览或启用单设备告警", "rollback": " 预览或回滚本项目启用的告警", "events": " 核对告警触发和恢复事件"}[step]
		entry := discoveryEntry{Name: name, Summary: "Modbus 机房环境监测 " + step + note, Method: "WORKFLOW", SideEffect: write, Confirm: write}
		workflows = append(workflows, entry)
		if (mode == "schema" || mode == "examples") && strings.Join(words, ".") == name {
			return reply(map[string]any{"operation": entry, "example_body": roomExample, "usage": roomHelp})
		}
	}
	if mode == "search" {
		rows = append(rows, workflows...)
	}
	switch mode {
	case "capabilities", "search":
		if mode == "capabilities" && len(words) != 0 {
			return fail("用法: tpctl capabilities [--json]")
		}
		if mode == "search" {
			if query == "" {
				return fail("用法: tpctl search 关键词")
			}
			matches := []discoveryEntry{}
			for _, e := range rows {
				s := strings.ToLower(strings.Join([]string{e.Name, e.Summary, e.Path, strings.Join(e.MCPTools, " "), strings.Join(e.Aliases, " "), strings.Join(e.Keywords, " ")}, " "))
				match := true
				for _, term := range strings.Fields(strings.ToLower(query)) {
					if !strings.Contains(s, term) {
						match = false
						break
					}
				}
				if match {
					matches = append(matches, e)
				}
			}
			rows = matches
		}
		return reply(map[string]any{"scope": "local", "version": version, "count": len(rows), "commands": rows, "workflows": workflows})
	default:
		name := strings.Join(words, ".")
		if name == "encore_rule_enable" {
			return reply(map[string]any{"mcp": mcpCatalog()[name], "choices": []string{"rules.enable", "rules.disable"}, "usage": "tpctl invoke encore_rule_enable enable|disable RULE_ID --version VERSION --confirm"})
		}
		c := cs.find(name)
		if c == nil {
			var err error
			c, err = resolveTool(cs, name)
			if err != nil {
				return fail(err.Error())
			}
		}
		if c != nil {
			if c.legacy {
				return reply(discoveryDetails(discoveryEntry{Name: c.name, Method: c.method, Path: c.path, GatewayPath: "/automation-core" + c.path, Legacy: true, Summary: c.summary, SideEffect: c.sideEffect}, c, mode))
			}
			for _, e := range rows {
				if e.Name == c.name || (strings.HasPrefix(name, "native-") && e.Method == c.method && e.Path == c.path) {
					details := discoveryDetails(e, cs.find(e.Name), mode)
					if name != c.name {
						invoked, _, err := invokeCommand(cs, []string{"invoke", name})
						if err != nil {
							return fail(err.Error())
						}
						details = discoveryDetails(e, invoked, mode)
						argv := details["argv_template"].([]string)
						for i, word := range argv {
							if word == strings.Split(e.Name, ".")[0] {
								argv = append(argv[:i], append([]string{"invoke", name}, argv[i+2:]...)...)
								break
							}
						}
						if invoked.mcp != nil && invoked.mcp.Key && !invoked.nativeMetadata {
							argv = append([]string{"--idempotency-key", "REPLACE_WITH_UNIQUE_OPERATION_KEY"}, argv...)
							details["idempotency"] = "explicit"
						}
						details["argv_template"] = argv
						details["requires_confirmation"] = invoked.confirm
						if _, focused := focusedTools[name]; !focused {
							details["arguments_file_usage"] = "tpctl invoke " + name + " --arguments request.json"
						}

					}
					return reply(details)
				}
			}
		}
		return fail("请指定已注册的命令，如 tpctl " + mode + " device.create，可使用 tpctl search 搜索")
	}
}

type discoveryFlag struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Help    string `json:"help,omitempty"`
	Default string `json:"default,omitempty"`
}

func discoveryDetails(e discoveryEntry, c *command, mode string) map[string]any {
	data := map[string]any{"operation": e}
	argv := strings.Split(e.Name, ".")
	flags := []discoveryFlag{}
	idem := "not_applicable"
	switch {
	case c.noIdempotency:
		idem = "unsupported"
	case c.sideEffect && (c.nativeMetadata || (c.mcp != nil && c.mcp.CLIName != "" && c.mcp.Key)):
		idem = "explicit"
		argv = append([]string{"--idempotency-key", "REPLACE_WITH_UNIQUE_OPERATION_KEY"}, argv...)
	case c.sideEffect:
		idem = "derived_or_explicit"
	}
	for _, a := range c.args {
		argv = append(argv, "{"+a+"}")
	}
	for _, f := range c.flags {
		flags = append(flags, discoveryFlag{f.name, f.kind, f.help, f.def})
		switch f.name {
		case "file":
			file := "request.json"
			if c.uploadFile {
				file = "image.png"
			} else {
				data["body_schema_status"] = "unavailable"
			}
			argv = append(argv, "--file", file)
		case "output-file":
			argv = append(argv, "--output-file", "readings.csv")
		case "samples":
			argv = append(argv, "--samples", "samples.json")
		}
	}
	switch e.Name {
	case "rules.enable", "rules.disable", "rules.update":
		argv = append(argv, "--version", "{currentVersion}")
	case "blueprints.preview":
		argv = append(argv, "--key", "{blueprintKey}")
	case "bindings.attach":
		argv = append(argv, "--scope-id", "{deviceID}")
	case "bundles.export":
		argv = append(argv, "--rules", "{ruleID}")
	}
	if c.requireIfMatch {
		argv = append(argv, "--if-match-file", "etag.txt")
	}
	if mode == "schema" {
		data["success_format"] = "tpctl_envelope"
		if c.nativeMetadata && !c.downloadFile {
			data["success_format"] = "native_response"
		}
		data["arguments"] = append([]string{}, c.args...)
		data["flags"] = flags
		data["idempotency"] = idem
		data["requires_if_match"] = c.requireIfMatch
		data["tenant_from_identity_only"] = c.nativeMetadata || c.business != nil || c.invoked
	}
	if body, ok := discoveryBodies[e.Name]; ok {
		data["body_schema_status"] = "partial"
		data["example_body"] = body.example
		data["notes"] = body.notes
		if mode == "schema" {
			data["body_schema"] = body.schema
		}
	}
	if sample, ok := requestExamples[e.Name]; ok {
		data["example_body"] = sample
		data["notes"] = "按目标实例替换占位符、版本号和参数。执行写操作前核对影响范围。"
	}
	if mode == "schema" {
		addContract(data, e.Name)
	} else {
		delete(data, "body_schema_status")
	}
	if e.Name == "template.validate" {
		data["notes"] = "使用目标环境的物模型、插件版本与摘要替换占位符和全零 schemaDigest。"
	}
	if e.Name == "rules.enable" || e.Name == "rules.create" {
		data["warning"] = "旧版服务可能将单设备告警应用到所有同指标设备。仅在已核验执行范围的版本启用，先保存停用规则并绑定。"
	}
	businessDetails(c, data, mode)
	if e.Name == "device.history" {
		data["notes"] = "社区版仅支持 from，不支持 to。"
	}
	if e.Name == "device.diagnostics" {
		data["notes"] = "from 与 to 须成对提供，时间范围不超过 31 天。recentFailureLimit 为 1 到 100。"
	}
	if macGateway() && notificationRoute(e.Path) {
		data["availability"] = "Mac 原生包未部署通知服务"
	} else if e.Optional {
		data["availability"] = "部署北向服务后设置 THINGSPANEL_ENABLE_NORTHBOUND=1"
	}
	if c.business != nil && c.communityAPI {
		data["mcp_availability"] = "独立 MCP 0.2.1rc1 显式启用 THINGSPANEL_ENABLE_COMMUNITY=1，托管模式不注册"
	}

	for _, q := range requiredQuery(c.name) {
		argv = append(argv, "--"+q, "{"+q+"}")
	}
	if c.mcp != nil && mode == "schema" {
		data["mcp"] = c.mcp
	}
	data["argv_template"] = argv
	return data
}

type discoveryBody struct {
	schema  json.RawMessage
	example json.RawMessage
	notes   string
}

// Curated subsets of the live decoders. Plugin-specific constraints must be
// resolved against the installed template, never imposed on other protocols.
var discoveryBodies = map[string]discoveryBody{
	"device.create": {
		json.RawMessage(`{"type":"object","required":["name","deviceKind"],"properties":{
 "name":{"type":"string","minLength":1,"maxLength":128},
 "deviceKind":{"enum":["standalone","gateway","subdevice"]},
 "deviceNumber":{"type":"string","minLength":1,"maxLength":128},
 "initialAdministrativeState":{"enum":["enabled","disabled"],"default":"enabled"},
 "templateId":{"type":["string","null"],"format":"uuid"},
 "gatewayId":{"type":["string","null"],"format":"uuid"},
 "subdeviceAddress":{"type":["string","null"],"maxLength":128},
 "initialGroupIds":{"type":"array","maxItems":100,"items":{"type":"string","format":"uuid"}},
 "deviceParameters":{"type":"object","maxProperties":100},
 "directAccess":{"type":["object","null"]}}}`),
		json.RawMessage(`{"name":"机房环境仪","deviceKind":"standalone","templateId":"{templateID}","deviceParameters":{"host":"192.168.1.100","port":502,"unitId":1}}`),
		"Modbus TCP 直连示例。先用 template list 选择已配置寄存器的模板，替换模板 UUID 和租户已授权的地址、端口、站号。templateId 和 directAccess 不能同时非空。MQTT 子设备先不填网关字段。网关激活后读取 gateway-membership 的 ETag，再用 device bind-gateway 绑定网关和地址，确认 active 后读取遥测。",
	},
	"device.update": {
		json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","minLength":1,"maxLength":128},"labels":{"type":"object"},"customFields":{"type":"object"}}}`),
		json.RawMessage(`{"name":"机房一号环境仪"}`),
		"先用 device get DEVICE_ID --save-etag etag.txt 保存当前版本。",
	},
	"group.create": {
		json.RawMessage(`{"type":"object","required":["name"],"properties":{"name":{"type":"string"},"description":{"type":["string","null"]},"parentId":{"type":["string","null"],"format":"uuid"},"sortOrder":{"type":"integer"}}}`),
		json.RawMessage(`{"name":"一号机房","sortOrder":1}`), "省略 parentId 创建根分组。",
	},
	"rules.validate": {
		json.RawMessage(`{"type":"object","required":["definition"],"properties":{"definition":` + ruleDefinitionSchema + `}}`),
		json.RawMessage(`{"definition":` + roomAlarmDefinition + `}`),
		"校验事件型告警策略，不保存；设备阈值与恢复条件由独立自动化定义。",
	},
	"rules.create": {
		json.RawMessage(`{"type":"object","required":["name","definition"],"properties":{"name":{"type":"string","minLength":1},"enabled":{"type":"boolean","default":false},"definition":` + ruleDefinitionSchema + `}}`),
		json.RawMessage(`{"name":"机房高温告警","enabled":false,"definition":` + roomAlarmDefinition + `}`),
		"先执行 rules validate。示例只创建停用的事件型告警策略，不含设备阈值、通知或控制；阈值自动化应绑定实际策略 ID，单独预览和批准启用。",
	},
	"device.set-state": {
		json.RawMessage(`{"type":"object","required":["state"],"properties":{"state":{"enum":["enabled","disabled"]}}}`),
		json.RawMessage(`{"state":"disabled"}`),
		"先用 device administrative-state 获取 ETag。停用可能中断数据采集。",
	},
	"device.renumber": {
		json.RawMessage(`{"type":"object","required":["deviceNumber","expectedDeviceVersion","reason"],"properties":{"deviceNumber":{"type":"string","minLength":1,"maxLength":128},"expectedDeviceVersion":{"type":"integer","minimum":1},"reason":{"type":"string","minLength":1,"maxLength":512}}}`),
		json.RawMessage(`{"deviceNumber":"ROOM-ENV-001","expectedDeviceVersion":1,"reason":"统一机房仪表编号"}`),
		"使用 device get 获取当前设备版本，核对编号引用后再修改。",
	},
	"device.bind-template": {
		json.RawMessage(`{"type":"object","required":["templateId"],"properties":{"templateId":{"type":["string","null"],"format":"uuid"},"deviceParameters":{"type":"object","maxProperties":100},"directAccess":{"type":["object","null"]}}}`),
		json.RawMessage(`{"templateId":"{templateID}","deviceParameters":{"host":"192.168.1.100","port":502,"unitId":1}}`),
		"用 device template 获取绑定的 ETag。替换为已授权目标地址、端口、站号，templateId 与 directAccess 不能同时非空。",
	},
	"device.bind-gateway": {
		json.RawMessage(`{"type":"object","required":["gatewayId","subdeviceAddress"],"properties":{"gatewayId":{"type":["string","null"],"format":"uuid"},"subdeviceAddress":{"type":["string","null"]}}}`),
		json.RawMessage(`{"gatewayId":"{gatewayID}","subdeviceAddress":"1"}`),
		"先用 device gateway 获取 ETag。仅用于子设备，两个字段须同时为空或同时非空。",
	},
	"group.add-members":    groupMembersBody,
	"group.remove-members": groupMembersBody,
	"group.move": {
		json.RawMessage(`{"type":"object","required":["parentId","expectedResourceVersion"],"properties":{"parentId":{"type":["string","null"],"format":"uuid"},"expectedResourceVersion":{"type":"integer","minimum":1}}}`),
		json.RawMessage(`{"parentId":"{parentID}","expectedResourceVersion":1}`),
		"用 group get 查询版本并替换示例值，parentId 为 null 表示移动到根层。",
	},
	"group.update": {
		json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"description":{"type":["string","null"]},"sortOrder":{"type":"integer"}}}`),
		json.RawMessage(`{"name":"机房环境监测"}`),
		"先用 group get 获取 ETag。",
	},
	"template.update": {
		json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","minLength":1,"maxLength":128},"configuration":{"type":"object"}}}`),
		json.RawMessage(`{"name":"机房环境仪 Modbus TCP"}`),
		"先用 template get 获取 ETag，变更配置前用 template references 核对影响范围。",
	},
	"template.create": {
		json.RawMessage(`{"type":"object","required":["name","configuration"],"properties":{
 "name":{"type":"string","minLength":1,"maxLength":128},"description":{"type":"string","maxLength":2000},
 "tags":{"type":"array","maxItems":32,"items":{"type":"string","maxLength":64}},
 "configuration":{"type":"object","properties":{"deviceKind":{"enum":["standalone","gateway","subdevice"]},"model":{"type":["object","null"]},"access":{"type":"object","properties":{"protocol":{"type":"string"},"providerId":{"type":["string","null"],"format":"uuid"},"parameters":{"type":"object"}}}}}}}`),
		json.RawMessage(roomTemplate),
		"Modbus TCP 1.0.2 示例。使用 thingmodels versions 和 provider list 核对已发布物模型、插件版本和摘要，替换全零 schemaDigest、占位符与版本。按仪表说明书调整 FC03 寄存器 140、450、913，温湿度乘 0.1。地址、端口、站号在 device create 填写。",
	},
}
