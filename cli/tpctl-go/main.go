package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

const version = "3.0.1-dev"

// ---------------------------------------------------------------------------
// Command description
// ---------------------------------------------------------------------------
//
// Every command is one row: a method, a path, a set of flags and a function
// that turns those flags into a request. There is no second implementation of
// any behaviour here — a command that needs a rule to exist calls the same
// endpoint the web page calls, so a CLI user and a browser user cannot get
// different answers to the same question.

type flagSpec struct {
	name string
	kind string // string | int | bool | kv | repeat
	help string
	def  string
}

type command struct {
	business                      *businessOp
	mcp                           *mcpOperation
	confirm, invoked, optionalKey bool
	name                          string
	usage                         string
	method                        string
	path                          string // ":id" placeholders, filled from positional args
	args                          []string
	flags                         []flagSpec
	build                         func(in *invocation) (any, map[string][]string, error)
	// sideEffect marks commands that can change something. They get an
	// idempotency key automatically; reads do not, because a read that is
	// retried twice is not a problem worth a header.
	sideEffect bool
	// headerOnlyKey keeps APIs that use the Idempotency-Key header from
	// receiving the automation-specific request_id field in their JSON body.
	headerOnlyKey bool
	communityAPI  bool
	noIdempotency bool

	nativeMetadata bool
	requireIfMatch bool
	downloadFile   bool
	uploadFile     bool
	// summary is the one-line help.
	summary string
	// verdict turns a 200 response into a non-zero exit when the answer is
	// "no". A validation command that exits 0 for an invalid body is useless in
	// CI, which is the whole reason it exists.
	verdict func(data []byte) *apiError
	// legacy marks the old tpctl spellings. They are kept so existing scripts
	// keep working; the mapping is printed by `tpctl help legacy`.
	legacy bool
}

type invocation struct {
	body   map[string]any
	cmd    *command
	args   []string
	values map[string][]string
	global globalFlags
}

func (in *invocation) last(name string) string {
	v := in.values[name]
	if len(v) == 0 {
		return ""
	}
	return v[len(v)-1]
}

func (in *invocation) has(name string) bool {
	_, ok := in.values[name]
	return ok
}

func (in *invocation) num(name string) (int, error) {
	raw := in.last(name)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("--%s 需要整数，收到 %q", name, raw)
	}
	return n, nil
}

func (in *invocation) boolean(name string) bool {
	raw := in.last(name)
	if raw == "" {
		return false
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return false
	}
	return b
}

// jsonFile reads --file/--samples. "-" means stdin, which is what makes
// `cat rule.json | tpctl rules create --file -` work.
func (in *invocation) jsonFile(name string) (map[string]any, error) {
	path := in.last(name)
	if path == "" {
		return nil, fmt.Errorf("需要 --%s", name)
	}
	raw, err := readFileOrStdin(path)
	if err != nil {
		return nil, err
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		// An array is accepted for --samples, wrapped into the request shape.
		var arr []any
		if name == "samples" && json.Unmarshal(raw, &arr) == nil && arr != nil {
			return map[string]any{name: arr}, nil
		}
		return nil, fmt.Errorf("--%s 不是合法 JSON 对象: %v", name, err)
	}
	if obj == nil {
		return nil, fmt.Errorf("--%s 需要 JSON 对象", name)
	}
	return obj, nil
}

func readFileOrStdin(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(path)
}

// pairs collects a repeatable --k=v flag into a map, and a repeatable
// --role name=id,id into a map of lists.
func (in *invocation) pairs(name string) (map[string]string, error) {
	out := map[string]string{}
	for _, raw := range in.values[name] {
		i := strings.Index(raw, "=")
		if i <= 0 {
			return nil, fmt.Errorf("--%s 需要 k=v，收到 %q", name, raw)
		}
		out[raw[:i]] = raw[i+1:]
	}
	return out, nil
}

func (in *invocation) listPairs(name string) (map[string][]string, error) {
	out := map[string][]string{}
	for _, raw := range in.values[name] {
		i := strings.Index(raw, "=")
		if i <= 0 {
			return nil, fmt.Errorf("--%s 需要 name=id[,id]，收到 %q", name, raw)
		}
		var ids []string
		for _, id := range strings.Split(raw[i+1:], ",") {
			if id = strings.TrimSpace(id); id != "" {
				ids = append(ids, id)
			}
		}
		out[raw[:i]] = append(out[raw[:i]], ids...)
	}
	return out, nil
}

// queryOf turns string flags into a query string, skipping the empty ones so a
// default never silently becomes a filter.
func queryOf(in *invocation, names ...string) map[string][]string {
	out := map[string][]string{}
	for _, n := range names {
		if v := in.last(n); v != "" {
			out[n] = []string{v}
		}
	}
	return out
}

func withQuery(base map[string][]string, extra map[string][]string) map[string][]string {
	if base == nil {
		base = map[string][]string{}
	}
	for k, v := range extra {
		base[k] = v
	}
	return base
}

// ---------------------------------------------------------------------------
// The table
// ---------------------------------------------------------------------------

func commands() commandsList {
	fileFlag := flagSpec{name: "file", kind: "string", help: "请求体 JSON 文件，- 表示标准输入"}

	base := []*command{
		{
			name: "rules.list", method: "GET", path: "/v1/rules",
			summary: "列出规则（分页）",
			flags: []flagSpec{
				{name: "kind", kind: "string", help: "automation|alarm|scene"},
				{name: "device", kind: "string", help: "按目标设备过滤"},
				{name: "device-config", kind: "string", help: "按设备模板过滤"},
				{name: "name", kind: "string", help: "名称包含"},
				{name: "enabled", kind: "string", help: "true|false"},
				{name: "has_alarm_step", kind: "bool", help: "仅含告警动作的规则"},
				{name: "limit", kind: "int", def: "50"},
				{name: "offset", kind: "int"},
			},
			build: func(in *invocation) (any, map[string][]string, error) {
				q := queryOf(in, "kind", "name", "enabled", "has_alarm_step", "limit", "offset")
				if v := in.last("device"); v != "" {
					q["device_id"] = []string{v}
				}
				if v := in.last("device-config"); v != "" {
					q["device_config_id"] = []string{v}
				}
				return nil, q, nil
			},
		},
		{
			name: "rules.get", method: "GET", path: "/v1/rules/:id",
			args: []string{"id"}, summary: "读取一条规则",
		},
		{
			name: "rules.create", method: "POST", path: "/v1/rules",
			sideEffect: true, summary: "创建规则（请求体来自 --file）",
			flags: []flagSpec{
				fileFlag,
				{name: "name", kind: "string", help: "覆盖请求体里的 name"},
				{name: "enabled", kind: "bool", help: "创建后立即启用"},
			},
			build: func(in *invocation) (any, map[string][]string, error) {
				body, err := in.jsonFile("file")
				if err != nil {
					return nil, nil, err
				}
				if v := in.last("name"); v != "" {
					body["name"] = v
				}
				if in.has("enabled") {
					body["enabled"] = in.boolean("enabled")
				}
				if _, ok := body["definition"]; !ok {
					return nil, nil, fmt.Errorf("请求体缺少 definition（用 --file 提供完整规则）")
				}
				return body, nil, nil
			},
		},
		{
			name: "rules.update", method: "PUT", path: "/v1/rules/:id",
			args: []string{"id"}, sideEffect: true, summary: "更新规则（乐观版本）",
			flags: []flagSpec{
				fileFlag,
				{name: "version", kind: "int", help: "客户端最后看到的版本"},
				{name: "preview-token", kind: "string", help: "变更预览返回的令牌"},
				{name: "force", kind: "bool", help: "明知会让设备值失效也要保存"},
			},
			build: func(in *invocation) (any, map[string][]string, error) {
				body, err := in.jsonFile("file")
				if err != nil {
					return nil, nil, err
				}
				n, err := in.num("version")
				if err != nil {
					return nil, nil, err
				}
				if n > 0 {
					body["version"] = n
				}
				if v := in.last("preview-token"); v != "" {
					body["previewToken"] = v
				}
				if in.boolean("force") {
					body["force"] = true
				}
				return body, nil, nil
			},
		},
		{
			name: "rules.enable", method: "POST", path: "/v1/rules/:id/enabled",
			args: []string{"id"}, sideEffect: true, summary: "启用规则",
			flags: []flagSpec{{name: "version", kind: "int"}},
			build: func(in *invocation) (any, map[string][]string, error) {
				return enabledBody(in, true)
			},
		},
		{
			name: "rules.disable", method: "POST", path: "/v1/rules/:id/enabled",
			args: []string{"id"}, sideEffect: true, summary: "停用规则",
			flags: []flagSpec{{name: "version", kind: "int"}},
			build: func(in *invocation) (any, map[string][]string, error) {
				return enabledBody(in, false)
			},
		},
		{
			name: "rules.delete", method: "DELETE", path: "/v1/rules/:id",
			args: []string{"id"}, sideEffect: true, summary: "删除规则（被引用时拒绝）",
			flags: []flagSpec{{name: "force", kind: "bool", help: "明知有引用也要删"}},
			build: func(in *invocation) (any, map[string][]string, error) {
				return map[string]any{"force": in.boolean("force")}, nil, nil
			},
		},
		{
			name: "rules.validate", method: "POST", path: "/v1/rule-validation",
			summary: "只校验不保存（与网页同一套校验）",
			flags:   []flagSpec{fileFlag},
			build: func(in *invocation) (any, map[string][]string, error) {
				return definitionBody(in)
			},
			verdict: invalidVerdict,
		},
		{
			name: "rules.simulate", method: "POST", path: "/v1/rules/:id/simulate",
			args: []string{"id"}, summary: "无副作用模拟（不控设备、不发通知）",
			flags: []flagSpec{
				{name: "samples", kind: "string", help: "样本 JSON 文件或 -"},
			},
			build: func(in *invocation) (any, map[string][]string, error) {
				body, err := in.jsonFile("samples")
				if err != nil {
					return nil, nil, err
				}
				if _, ok := body["samples"]; !ok {
					return nil, nil, fmt.Errorf("--samples 需要 {\"samples\":[...]} 或直接一个数组")
				}
				return body, nil, nil
			},
		},
		{
			name: "rules.preview", method: "POST", path: "/v1/rules/:id/change-preview",
			args: []string{"id"}, summary: "变更预览（保存前看影响范围与令牌）",
			flags: []flagSpec{fileFlag},
			build: func(in *invocation) (any, map[string][]string, error) {
				return definitionBody(in)
			},
		},
		{
			name: "rules.check", method: "POST", path: "/v1/rules/:id/revision-check",
			args: []string{"id"}, summary: "新正文能不能套用已有设备值",
			flags: []flagSpec{fileFlag},
			build: func(in *invocation) (any, map[string][]string, error) {
				return definitionBody(in)
			},
			verdict: incompatibleVerdict,
		},
		{
			name: "rules.explain", method: "GET", path: "/v1/rules/:id/explain",
			args: []string{"id"}, summary: "为什么没跑（含没有运行记录的情况）",
			flags: []flagSpec{
				{name: "device", kind: "string"},
				{name: "from", kind: "string", help: "RFC3339"},
				{name: "to", kind: "string", help: "RFC3339"},
			},
			build: func(in *invocation) (any, map[string][]string, error) {
				q := queryOf(in, "from", "to")
				if v := in.last("device"); v != "" {
					q["device_id"] = []string{v}
				}
				return nil, q, nil
			},
		},
		{
			name: "rules.run", method: "POST", path: "/v1/rules/:id/run",
			args: []string{"id"}, sideEffect: true, summary: "真实执行一次（会控设备）",
			flags: []flagSpec{{name: "device", kind: "string"}},
			build: func(in *invocation) (any, map[string][]string, error) {
				body := map[string]any{}
				if v := in.last("device"); v != "" {
					body["device_id"] = v
				}
				return body, nil, nil
			},
		},
		{
			name: "rules.runs", method: "GET", path: "/v1/rules/:id/runs",
			args: []string{"id"}, summary: "运行日志（分页 + 状态集合 + 时间窗）",
			flags: []flagSpec{
				{name: "status", kind: "string", help: "逗号分隔的集合"},
				{name: "limit", kind: "int", def: "50"},
				{name: "offset", kind: "int"},
				{name: "before", kind: "string"},
				{name: "after", kind: "string"},
			},
			build: func(in *invocation) (any, map[string][]string, error) {
				return nil, queryOf(in, "status", "limit", "offset", "before", "after"), nil
			},
		},
		{
			name: "runs.get", method: "GET", path: "/v1/runs/:runId",
			args: []string{"runId"}, summary: "运行详情（步骤、目标、出站意图）",
		},
		{
			name: "bindings.list", method: "GET", path: "/v1/rules/:id/bindings",
			args: []string{"id"}, summary: "一条规则的绑定",
		},
		{
			name: "bindings.attach", method: "POST", path: "/v1/rules/:id/bindings",
			args: []string{"id"}, sideEffect: true, summary: "挂到设备或模板（可带参数覆盖）",
			flags: []flagSpec{
				{name: "scope", kind: "string", help: "device|device_config"},
				{name: "scope-id", kind: "string"},
				{name: "params", kind: "kv", help: "k=v，可重复"},
			},
			build: func(in *invocation) (any, map[string][]string, error) {
				scope := in.last("scope")
				if scope == "" {
					scope = "device"
				}
				if scope != "device" && scope != "device_config" {
					return nil, nil, fmt.Errorf("--scope 只能是 device 或 device_config")
				}
				id := in.last("scope-id")
				if id == "" {
					return nil, nil, fmt.Errorf("需要 --scope-id")
				}
				params, err := in.pairs("params")
				if err != nil {
					return nil, nil, err
				}
				return map[string]any{
					"scope_type": scope, "scope_id": id, "params": params,
				}, nil, nil
			},
		},
		{
			name: "bindings.detach", method: "DELETE", path: "/v1/bindings/:id",
			args: []string{"id"}, sideEffect: true, summary: "脱离（保留证据，不删行）",
		},
		{
			name: "bindings.device", method: "GET", path: "/v1/device-automation/:deviceId",
			args: []string{"deviceId"}, summary: "这台设备真正生效的规则",
		},
		{
			name: "bindings.template", method: "GET", path: "/v1/device-configs/:id/bindings",
			args: []string{"id"}, summary: "模板的绑定与对账",
		},
		{
			name: "bindings.reconcile", method: "POST", path: "/v1/binding-reconcile",
			sideEffect: true, summary: "孤儿绑定与幽灵等待窗对账（默认只报告）",
			flags: []flagSpec{{name: "apply", kind: "bool", help: "真的脱离并清理"}},
			build: func(in *invocation) (any, map[string][]string, error) {
				return map[string]any{"apply": in.boolean("apply")}, nil, nil
			},
		},
		{
			name: "bundles.export", method: "POST", path: "/v1/bundles/export",
			summary: "导出资源包（规则以业务键、设备以角色出包）",
			flags: []flagSpec{
				{name: "rules", kind: "string", help: "逗号分隔的规则 id"},
				{name: "key", kind: "string", help: "包的业务键"},
				{name: "version", kind: "string"},
			},
			build: func(in *invocation) (any, map[string][]string, error) {
				ids := splitList(in.last("rules"))
				if len(ids) == 0 {
					return nil, nil, fmt.Errorf("需要 --rules id[,id]")
				}
				body := map[string]any{"ruleIds": ids}
				if v := in.last("key"); v != "" {
					body["bundleKey"] = v
				}
				if v := in.last("version"); v != "" {
					body["version"] = v
				}
				return body, nil, nil
			},
		},
		{
			name: "bundles.preview", method: "POST", path: "/v1/bundles/preview",
			summary: "预演导入（不写库）",
			flags:   bundleFlags(),
			build: func(in *invocation) (any, map[string][]string, error) {
				return bundleBody(in, false)
			},
		},
		{
			name: "bundles.import", method: "POST", path: "/v1/bundles/import",
			sideEffect: true, summary: "导入资源包（失败可 --resume）",
			flags: append(bundleFlags(), flagSpec{name: "resume", kind: "bool"}),
			build: func(in *invocation) (any, map[string][]string, error) {
				return bundleBody(in, in.boolean("resume"))
			},
		},
		{
			name: "bundles.imports", method: "GET", path: "/v1/bundles/imports",
			summary: "导入历史",
		},
		{
			name: "bundles.importGet", method: "GET", path: "/v1/bundles/imports/:id",
			args: []string{"id"}, summary: "一次导入的详情与恢复点",
		},
		{
			name: "alarms.list", method: "GET", path: "/v1/alarms",
			summary: "告警查询",
			flags: []flagSpec{
				{name: "policy", kind: "string"},
				{name: "subject", kind: "string"},
				{name: "state", kind: "string"},
				{name: "limit", kind: "int", def: "50"},
			},
			build: func(in *invocation) (any, map[string][]string, error) {
				q := queryOf(in, "state", "limit")
				if v := in.last("policy"); v != "" {
					q["policy_id"] = []string{v}
				}
				if v := in.last("subject"); v != "" {
					q["subject_id"] = []string{v}
				}
				return nil, q, nil
			},
		},
		{
			name: "alarms.get", method: "GET", path: "/v1/alarms/:id",
			args: []string{"id"}, summary: "一条告警",
		},
		{
			name: "alarms.ack", method: "POST", path: "/v1/alarms/:id/ack",
			args: []string{"id"}, sideEffect: true, summary: "确认（只记“有人知道了”）",
			flags: []flagSpec{{name: "actor", kind: "string"}, {name: "note", kind: "string"}},
			build: func(in *invocation) (any, map[string][]string, error) {
				body := map[string]any{}
				if v := in.last("actor"); v != "" {
					body["actor"] = v
				}
				if v := in.last("note"); v != "" {
					body["note"] = v
				}
				return body, nil, nil
			},
		},
		{
			name: "alarms.transitions", method: "GET", path: "/v1/alarms/:id/transitions",
			args: []string{"id"}, summary: "这条告警的转换历史",
		},
		{
			name: "blueprints.list", method: "GET", path: "/v1/blueprints",
			summary: "能力与模板发现",
		},
		{
			name: "blueprints.preview", method: "POST", path: "/v1/blueprint-preview",
			summary: "模板预演（不落库）",
			flags: []flagSpec{
				{name: "key", kind: "string"}, {name: "version", kind: "int"},
				{name: "params", kind: "kv"},
				{name: "device", kind: "string"}, {name: "device-config", kind: "string"},
			},
			build: func(in *invocation) (any, map[string][]string, error) {
				params, err := in.pairs("params")
				if err != nil {
					return nil, nil, err
				}
				body := map[string]any{"blueprintKey": in.last("key"), "params": params}
				if n, _ := in.num("version"); n > 0 {
					body["version"] = n
				}
				if v := in.last("device"); v != "" {
					body["deviceIds"] = []string{v}
				}
				if v := in.last("device-config"); v != "" {
					body["deviceConfigIds"] = []string{v}
				}
				return body, nil, nil
			},
		},
		{
			name: "blueprints.instantiate", method: "POST", path: "/v1/blueprints/:key/instantiate",
			args: []string{"key"}, sideEffect: true, summary: "按模板创建规则",
			flags: []flagSpec{
				{name: "name", kind: "string"}, {name: "version", kind: "int"},
				{name: "params", kind: "kv"},
				{name: "device", kind: "string"}, {name: "device-config", kind: "string"},
			},
			build: func(in *invocation) (any, map[string][]string, error) {
				params, err := in.pairs("params")
				if err != nil {
					return nil, nil, err
				}
				body := map[string]any{"params": params}
				if v := in.last("name"); v != "" {
					body["name"] = v
				}
				if n, _ := in.num("version"); n > 0 {
					body["version"] = n
				}
				if v := in.last("device"); v != "" {
					body["deviceIds"] = []string{v}
				}
				if v := in.last("device-config"); v != "" {
					body["deviceConfigIds"] = []string{v}
				}
				return body, nil, nil
			},
		},

		// ---- legacy spellings -------------------------------------------------
		{
			name: "automations.create", method: "POST", path: "/v1/rules",
			legacy: true, sideEffect: true, summary: "旧名，等价于 rules.create",
			flags: []flagSpec{fileFlag, {name: "name", kind: "string"},
				{name: "enabled", kind: "bool"}},
			build: func(in *invocation) (any, map[string][]string, error) {
				return commands().find("rules.create").build(in)
			},
		},
		{
			name: "automations.list", method: "GET", path: "/v1/rules",
			legacy: true, summary: "旧名，等价于 rules.list",
			flags: []flagSpec{{name: "limit", kind: "int", def: "50"},
				{name: "offset", kind: "int"}},
			build: func(in *invocation) (any, map[string][]string, error) {
				return nil, queryOf(in, "limit", "offset"), nil
			},
		},
		{
			name: "automations.switch", method: "POST", path: "/v1/rules/:id/enabled",
			args: []string{"id"}, legacy: true, sideEffect: true,
			summary: "旧名，等价于 rules.enable/rules.disable",
			flags: []flagSpec{
				{name: "version", kind: "int"},
				{name: "on", kind: "bool", help: "启用（默认）"},
				{name: "off", kind: "bool", help: "停用"},
			},
			build: func(in *invocation) (any, map[string][]string, error) {
				return enabledBody(in, !in.boolean("off"))
			},
		},
		{
			name: "automations.delete", method: "DELETE", path: "/v1/rules/:id",
			args: []string{"id"}, legacy: true, sideEffect: true,
			summary: "旧名，等价于 rules.delete",
			flags:   []flagSpec{{name: "force", kind: "bool"}},
			build: func(in *invocation) (any, map[string][]string, error) {
				return map[string]any{"force": in.boolean("force")}, nil, nil
			},
		},
	}
	added := append(thingModelCommands(), communityDeviceCommands()...)
	added = append(added, notificationCommands()...)
	native := nativeMetadataCommands()
	native = append(native, &command{name: "artifact.download", method: "GET", path: "/api/v2/metadata-downloads/:downloadID", args: []string{"downloadID"}, flags: []flagSpec{{name: "output-file", kind: "string", help: "新文件路径，不覆盖已有文件"}}, nativeMetadata: true, downloadFile: true, summary: "校验 SHA-256 并下载导出文件"})
	native = append(native, &command{name: "native-assets.upload", method: "POST", path: "/api/v2/file-assets", flags: []flagSpec{{name: "file", kind: "string", help: "模板图片文件"}}, nativeMetadata: true, sideEffect: true, headerOnlyKey: true, uploadFile: true, summary: "上传模板图片"})
	added = append(added, native...)
	for _, c := range native {
		alias := *c
		for _, pair := range [][2]string{{"native-devices.", "device."}, {"native-templates.", "template."}, {"native-groups.", "group."}, {"native-operations.", "operation."}, {"native-assets.", "asset."}, {"native-providers.", "provider."}} {
			if strings.HasPrefix(c.name, pair[0]) {
				alias.name = pair[1] + strings.TrimPrefix(c.name, pair[0])
				added = append(added, &alias)
				break
			}
		}
	}
	for _, cmd := range added {

		if cmd.nativeMetadata && cmd.method == "GET" && !cmd.downloadFile {
			cmd.flags = append(cmd.flags, flagSpec{name: "save-etag", kind: "string", help: "将响应中的原样 ETag 保存到新文件"})
		}
		if cmd.requireIfMatch {
			cmd.flags = append(cmd.flags, flagSpec{name: "if-match-file", kind: "string", help: "读取保存的原样强 ETag"})
		}
	}
	return registerBusiness(append(base, added...))
}

func enabledBody(in *invocation, enabled bool) (any, map[string][]string, error) {
	body := map[string]any{"enabled": enabled}
	n, err := in.num("version")
	if err != nil {
		return nil, nil, err
	}
	if n > 0 {
		body["version"] = n
	}
	return body, nil, nil
}

func definitionBody(in *invocation) (any, map[string][]string, error) {
	body, err := in.jsonFile("file")
	if err != nil {
		return nil, nil, err
	}
	if _, ok := body["definition"]; ok {
		return body, nil, nil
	}
	// A file that is itself the definition is the common case when somebody
	// exports one body from the web page, so accept it as such.
	return map[string]any{"definition": body}, nil, nil
}

func bundleFlags() []flagSpec {
	return []flagSpec{
		{name: "file", kind: "string", help: "资源包 JSON，- 表示标准输入"},
		{name: "role", kind: "repeat", help: "角色=设备id[,id]，可重复"},
		{name: "template", kind: "kv", help: "模板键=本地模板 id"},
		{name: "slot", kind: "kv", help: "插槽=本地通知策略 id"},
	}
}

func bundleBody(in *invocation, resume bool) (any, map[string][]string, error) {
	pkg, err := in.jsonFile("file")
	if err != nil {
		return nil, nil, err
	}
	roles, err := in.listPairs("role")
	if err != nil {
		return nil, nil, err
	}
	templates, err := in.pairs("template")
	if err != nil {
		return nil, nil, err
	}
	slots, err := in.pairs("slot")
	if err != nil {
		return nil, nil, err
	}
	manifest := pkg
	if m, ok := pkg["manifest"]; ok {
		if mm, ok := m.(map[string]any); ok {
			manifest = mm
		}
	}
	body := map[string]any{"manifest": manifest}
	if len(roles) > 0 {
		body["roleMapping"] = roles
	}
	if len(templates) > 0 {
		body["templateMapping"] = templates
	}
	if len(slots) > 0 {
		body["notifyChoices"] = slots
	}
	if resume {
		body["resume"] = true
	}
	return body, nil, nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (cs commandsList) find(name string) *command {
	for _, c := range cs {
		if c.name == name {
			return c
		}
	}
	return nil
}

type commandsList []*command

// ---------------------------------------------------------------------------
// Global flags and dispatch
// ---------------------------------------------------------------------------

type globalFlags struct {
	explicitBase, gateway, dryRun bool
	baseURL                       string
	token                         string
	tenant                        string
	timeout                       time.Duration
	idempotencyKey                string
	raw                           bool
	pretty                        bool
}

func defaultGlobal() globalFlags {
	base := os.Getenv("TPCTL_BASE_URL")
	if base == "" {
		base = "http://localhost:4000"
	}
	token := os.Getenv("TPCTL_TOKEN")
	if token == "" {
		token = os.Getenv("TP_AUTH_TOKEN")
	}
	return globalFlags{
		baseURL: base,
		token:   token,
		tenant:  os.Getenv("TPCTL_TENANT"),
		timeout: 30 * time.Second,
		pretty:  true,
	}
}

// run is the whole program, minus os.Exit. Keeping it a function is what makes
// the tests able to assert on exit codes without spawning a process.
func run(argv []string, stdout, stderr io.Writer) int {
	g := defaultGlobal()
	args, code := parseGlobals(argv, &g, stderr)
	if code != exitOK {
		return code
	}
	if len(args) > 1 && (args[len(args)-1] == "--help" || args[len(args)-1] == "-h") {
		args = []string{"help", strings.Join(args[:min(2, len(args)-1)], ".")}
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		printHelp(stdout, args)
		return exitOK
	}
	if args[0] == "version" || args[0] == "--version" {
		fmt.Fprintf(stdout, "tpctl %s\n", version)
		return exitOK
	}
	if args[0] == "legacy" {
		printLegacy(stdout)
		return exitOK
	}

	if code, handled := runDiscovery(args, stdout, stderr); handled {
		return code
	}
	switch args[0] {
	case "room":
		for _, word := range argv {
			if word == "--dry-run" {
				g.dryRun = true
			}
		}
		return runRoom(args, g, stdout, stderr)
	case "login", "logout", "context", "doctor", "whoami":
		if g.dryRun {
			return usageErr(stderr, "登录与环境管理不支持 --dry-run")
		}
		code, _ := runContext(args, &g, stdout, stderr)
		return code
	}
	cs := commands()
	cmd, rest, err := pickCommand(cs, args)
	if err != nil {
		writeError(stdout, stderr, g, "", "", &apiError{
			Code: "usage", Message: err.Error(), ExitCode: exitUsage,
		})
		return exitUsage
	}

	in, perr := parseCommandFlags(cmd, rest, &g)
	if perr == nil {
		in.cmd = cmd
		perr = loadMCPArguments(in, &g)
	}
	if perr != nil {
		writeError(stdout, stderr, g, cmd.name, "", &apiError{
			Code: "usage", Message: perr.Error(), ExitCode: exitUsage,
		})
		return exitUsage
	}
	// A missing flag value must never swallow the preview switch and turn it into a real write.
	for _, word := range argv {
		if word == "--dry-run" && !g.dryRun {
			writeError(stdout, stderr, g, cmd.name, "", &apiError{Code: "usage", Message: "--dry-run 不能作为其他选项的值", ExitCode: exitUsage})
			return exitUsage
		}
	}
	if cmd.sideEffect && !g.dryRun {
		if v := os.Getenv("TPCTL_READ_ONLY"); v != "" && v != "0" && v != "false" {
			writeError(stdout, stderr, g, cmd.name, "", &apiError{Code: "read_only", Message: "TPCTL_READ_ONLY 已阻止写入。可用 --dry-run 检查请求。", ExitCode: exitDenied})
			return exitDenied
		}
	}
	if code, handled := runContext(args, &g, stdout, stderr); handled {
		return code
	}
	if (g.gateway || macGateway()) && needsCorePrefix(cmd.path) {
		g.baseURL = strings.TrimRight(g.baseURL, "/") + "/automation-core"
	}
	in.cmd = cmd
	in.global = g
	if err := validateBusiness(in); err != nil {
		writeError(stdout, stderr, g, cmd.name, "", &apiError{Code: "usage", Message: err.Error(), ExitCode: exitUsage})
		return exitUsage
	}
	if cmd.nativeMetadata && g.tenant != "" {
		writeError(stdout, stderr, g, cmd.name, "", &apiError{Code: "usage", Message: "原生元数据接口由授权身份确定租户，请勿设置 --tenant 或 TPCTL_TENANT", ExitCode: exitUsage})
		return exitUsage
	}
	if cmd.nativeMetadata && !validNativeBaseURL(g.baseURL) {
		writeError(stdout, stderr, g, cmd.name, "", &apiError{Code: "usage", Message: "原生接口需要 HTTPS；仅本机回环地址允许 HTTP", ExitCode: exitUsage})
		return exitUsage
	}
	if cmd.nativeMetadata && cmd.sideEffect && !cmd.noIdempotency && !validNativeIdempotencyKey(g.idempotencyKey) {
		writeError(stdout, stderr, g, cmd.name, "", &apiError{Code: "usage", Message: "原生元数据写入需要 --idempotency-key（8–128 字符），重试时使用同一键", ExitCode: exitUsage})
		return exitUsage
	}
	ifMatch := in.last("if-match")
	if etagFile := in.last("if-match-file"); etagFile != "" {
		if ifMatch != "" {
			writeError(stdout, stderr, g, cmd.name, "", &apiError{Code: "usage", Message: "--if-match 与 --if-match-file 不能同时使用", ExitCode: exitUsage})
			return exitUsage
		}
		data, err := os.ReadFile(etagFile)
		if err != nil || len(data) > 512 {
			writeError(stdout, stderr, g, cmd.name, "", &apiError{Code: "usage", Message: "无法读取 ETag 文件", ExitCode: exitUsage})
			return exitUsage
		}
		ifMatch = string(data)
		in.values["if-match"] = []string{ifMatch}
	}
	if cmd.requireIfMatch && (len(ifMatch) < 2 || !strings.HasPrefix(ifMatch, "\"") || !strings.HasSuffix(ifMatch, "\"") || strings.ContainsAny(ifMatch[1:len(ifMatch)-1], "\"\r\n")) {
		writeError(stdout, stderr, g, cmd.name, "", &apiError{Code: "usage", Message: "需要 --if-match 和资源读取返回的原样强 ETag（包含引号）", ExitCode: exitUsage})
		return exitUsage
	}
	if cmd.noIdempotency && g.idempotencyKey != "" {
		writeError(stdout, stderr, g, cmd.name, "", &apiError{Code: "usage", Message: "此接口不保证幂等，不能使用 --idempotency-key", ExitCode: exitUsage})
		return exitUsage
	}

	body, query, berr := buildRequest(in)
	if berr != nil {
		writeError(stdout, stderr, g, cmd.name, "", &apiError{
			Code: "usage", Message: berr.Error(), ExitCode: exitUsage,
		})
		return exitUsage
	}

	path, perr2 := fillPath(cmd, in.args)
	if perr2 != nil {
		writeError(stdout, stderr, g, cmd.name, "", &apiError{
			Code: "usage", Message: perr2.Error(), ExitCode: exitUsage,
		})
		return exitUsage
	}
	if cmd.invoked && cmd.mcp != nil {
		if cmd.mcp.Body && body == nil {
			writeError(stdout, stderr, g, cmd.name, "", &apiError{Code: "usage", Message: "该工具需要请求体", ExitCode: exitUsage})
			return exitUsage
		}
		if fields, ok := body.(map[string]any); cmd.mcp.Location == "body" && ok && fields["request_id"] != nil && fields["request_id"] != g.idempotencyKey {
			writeError(stdout, stderr, g, cmd.name, "", &apiError{Code: "usage", Message: "request_id 与幂等键不一致", ExitCode: exitUsage})
			return exitUsage
		}
	}
	if g.dryRun {
		return localPreview(in, body, stdout, stderr)
	}
	if cmd.downloadFile {
		c := newClient(g.baseURL, g.token, "", g.timeout)
		if err := downloadMetadataArtifact(c, in.args[0], in.last("output-file")); err != nil {
			writeError(stdout, stderr, g, cmd.name, "", &apiError{Code: "download_failed", Message: err.Error(), ExitCode: exitError})
			return exitError
		}
		body, _ := json.Marshal(map[string]string{"file": in.last("output-file"), "downloadId": in.args[0]})
		writeSuccess(stdout, g, cmd.name, "", "", &response{status: 200, body: body})
		return exitOK
	}
	if cmd.uploadFile {
		c := newClient(g.baseURL, g.token, "", g.timeout)
		requestID := newRequestID()
		resp, apiErr := uploadNativeAsset(c, in.last("file"), g.idempotencyKey, requestID)
		if apiErr != nil {
			if resp != nil && resp.requestID != "" {
				requestID = resp.requestID
			}
			writeError(stdout, stderr, g, cmd.name, requestID, apiErr)
			return apiErr.ExitCode
		}
		g.raw = true
		writeSuccess(stdout, g, cmd.name, requestID, g.idempotencyKey, resp)
		return exitOK
	}

	idem := ""
	if cmd.sideEffect && !cmd.noIdempotency {
		idem = g.idempotencyKey
		if idem == "" && !cmd.optionalKey {
			keyPath := cmd.path
			if cmd.headerOnlyKey {
				keyPath = path + "\n" + ifMatch
			}
			idem = intentKey(intentLabel(cmd), cmd.method+" "+keyPath, body)
		}
		// The key goes into the body as well as the header. Encore's typed
		// handlers cannot see headers, so a header-only key is a key the
		// service never reads — the retry would create a second run.
		if !cmd.headerOnlyKey {
			body = withRequestID(body, idem)
		}
	}
	requestID := newRequestID()

	c := newClient(g.baseURL, g.token, g.tenant, g.timeout)
	c.communityAPI = cmd.communityAPI
	c.ifMatch = ifMatch
	if err := secondaryToken(c, cmd.name); err != nil {
		writeError(stdout, stderr, g, cmd.name, "", &apiError{Code: "usage", Message: err.Error(), ExitCode: exitUsage})
		return exitUsage
	}
	if cmd.invoked && cmd.mcp != nil && cmd.mcp.Location == "body" {
		idem = ""
	}
	resp, apiErr := c.call(cmd.method, path, toValues(query), body, idem, requestID)
	if apiErr != nil {
		if cmd.business != nil {
			apiErr.Message = "请求失败，请核对命令参数、服务状态与身份权限"
			apiErr.Fields = nil
		}
		if (cmd.business != nil || cmd.invoked) && cmd.sideEffect && apiErr.HTTPStatus >= 500 {
			apiErr.Code = "outcome_unknown"
			apiErr.ExitCode = exitUnknownOutcome
			apiErr.Message = "写入结果未知，先核对服务端状态"
			apiErr.Retryable = false
		}
		if (cmd.noIdempotency || cmd.optionalKey) && cmd.sideEffect {
			apiErr.Retryable = false
			apiErr.Hint = "此操作不保证幂等，请先查询结果，勿自动重试。"
		}
		if !cmd.sideEffect && apiErr.Code == "outcome_unknown" {
			apiErr.Code, apiErr.ExitCode, apiErr.Message = "unavailable", exitUnavailable, "服务不可达: "+apiErr.Message
		}
		if resp != nil && resp.requestID != "" {
			requestID = resp.requestID
		}
		writeError(stdout, stderr, g, cmd.name, requestID, apiErr)
		return apiErr.ExitCode
	}
	if resp.requestID != "" {
		requestID = resp.requestID
	}
	if cmd.business != nil {
		secrets := []string{c.token, c.marketToken, c.visBearer, c.visToken}
		if obj, ok := body.(map[string]any); ok {
			for _, key := range []string{"marketToken", "market_token", "password"} {
				if s, ok := obj[key].(string); ok {
					secrets = append(secrets, s)
				}
			}
		}
		resp.body = redactBusiness(resp.body, secrets...)
	}
	if cmd.verdict != nil {
		if v := cmd.verdict(resp.body); v != nil {
			if cmd.business != nil {
				v.Message = "业务请求被拒绝，请按应用错误码核对参数与权限"
				resp.body = nil
			}
			writeVerdict(stdout, stderr, g, cmd.name, requestID, resp, v)
			return v.ExitCode
		}
	}
	if cmd.nativeMetadata {
		if target := in.last("save-etag"); target != "" {
			if resp.etag == "" {
				writeError(stdout, stderr, g, cmd.name, requestID, &apiError{Code: "missing_etag", Message: "服务端响应没有 ETag", ExitCode: exitError})
				return exitError
			}
			file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				writeError(stdout, stderr, g, cmd.name, requestID, &apiError{Code: "etag_save_failed", Message: "无法创建 ETag 文件: " + err.Error(), ExitCode: exitError})
				return exitError
			}
			_, err = file.WriteString(resp.etag)
			if closeErr := file.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				_ = os.Remove(target)
				writeError(stdout, stderr, g, cmd.name, requestID, &apiError{Code: "etag_save_failed", Message: "无法保存 ETag 文件", ExitCode: exitError})
				return exitError
			}
		}
		g.raw = true // native JSON is the service's official envelope
	}
	writeSuccess(stdout, g, cmd.name, requestID, idem, resp)
	return exitOK
}

func validNativeIdempotencyKey(key string) bool {
	if len(key) < 8 || len(key) > 128 {
		return false
	}
	for _, c := range key {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._:-", c)) {
			return false
		}
	}
	return true
}

func validNativeBaseURL(base string) bool {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// invalidVerdict reads the validation report and turns "valid": false into a
// failing exit code. The report itself is still printed: "why" is the useful
// part, "no" is only the signal.
func invalidVerdict(data []byte) *apiError {
	var report struct {
		Valid  bool `json:"valid"`
		Issues []struct {
			Field   string `json:"field"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"issues"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return nil
	}
	if report.Valid {
		return nil
	}
	return &apiError{
		Code: "invalid_definition", AppCode: "invalid_definition",
		Message:  fmt.Sprintf("定义不合法：%d 处问题", len(report.Issues)),
		Fields:   toFieldErrors(report.Issues),
		ExitCode: exitInvalid,
	}
}

// incompatibleVerdict does the same for "can this body carry the device values
// that already exist?".
func incompatibleVerdict(data []byte) *apiError {
	var report struct {
		Compatible bool `json:"compatible"`
		Issues     []struct {
			Field   string `json:"field"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"issues"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return nil
	}
	if report.Compatible {
		return nil
	}
	return &apiError{
		Code: "failed_precondition", AppCode: "binding_incompatible",
		Message:  "新版本套不上已有设备的参数值",
		Fields:   toFieldErrors(report.Issues),
		ExitCode: exitConflict,
	}
}

func toFieldErrors(issues []struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}) []fieldError {
	out := make([]fieldError, 0, len(issues))
	for _, i := range issues {
		out = append(out, fieldError{Field: i.Field, Code: i.Code, Message: i.Message})
	}
	return out
}

func buildRequest(in *invocation) (any, map[string][]string, error) {
	if in.cmd.build == nil {
		return nil, nil, nil
	}
	return in.cmd.build(in)
}

// withRequestID copies the derived idempotency key into the request body.
//
// The header stays (it is what a proxy or a log reads), but the service reads
// the body: an Encore typed handler has no access to headers, so a key that
// only travels in one is a key the service never sees.
func withRequestID(body any, key string) any {
	m, ok := body.(map[string]any)
	if !ok || key == "" {
		return body
	}
	out := make(map[string]any, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	out["request_id"] = key
	return out
}

// intentLabel names an endpoint in the key by its first spelling, so an alias
// and its replacement do not produce two different keys for one request.
func intentLabel(cmd *command) string {
	if cmd.legacy {
		for _, c := range commands() {
			if c.method == cmd.method && c.path == cmd.path && !c.legacy {
				return c.name
			}
		}
	}
	return cmd.name
}

func fillPath(cmd *command, args []string) (string, error) {
	if len(args) != len(cmd.args) {
		return "", fmt.Errorf("%s 需要参数: %s", cmd.name, strings.Join(cmd.args, " "))
	}
	path := cmd.path
	for i, name := range cmd.args {
		if cmd.name == "user.get" {
			switch strings.ToLower(strings.TrimSpace(args[i])) {
			case "logout", "refresh", "detail", "selector":
				return "", fmt.Errorf("请提供用户 ID")
			}
		}
		if strings.TrimSpace(args[i]) == "" {
			// An empty id would turn /v1/rules/:id/enabled into
			// /v1/rules//enabled, which is a 404 that reads like "this rule
			// does not exist" instead of "you forgot the id".
			return "", fmt.Errorf("%s 的 <%s> 不能为空", cmd.name, name)
		}
		if strings.ContainsAny(args[i], "/?#%\\\r\n") || args[i] == "." || args[i] == ".." {
			return "", fmt.Errorf("%s 的 <%s> 不能包含路径或查询分隔符", cmd.name, name)
		}
		path = strings.Replace(path, ":"+name, args[i], 1)
	}
	return path, nil
}

func parseGlobals(argv []string, g *globalFlags, stderr io.Writer) ([]string, int) {
	var out []string
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if !strings.HasPrefix(a, "--") {
			out = append(out, argv[i:]...)
			break
		}
		name, value, hasValue := splitFlag(a)
		next := func() (string, bool) {
			if hasValue {
				return value, true
			}
			if i+1 < len(argv) {
				i++
				return argv[i], true
			}
			return "", false
		}
		switch name {
		case "version":
			return []string{"version"}, exitOK
		case "base-url":
			v, ok := next()
			if !ok {
				return nil, usageErr(stderr, "--base-url 需要值")
			}
			g.baseURL = v
			g.explicitBase = true
		case "token":
			v, ok := next()
			if !ok {
				return nil, usageErr(stderr, "--token 需要值")
			}
			g.token = v
		case "tenant":
			v, ok := next()
			if !ok {
				return nil, usageErr(stderr, "--tenant 需要值")
			}
			g.tenant = v
		case "timeout":
			v, ok := next()
			if !ok {
				return nil, usageErr(stderr, "--timeout 需要值")
			}
			d, err := time.ParseDuration(v)
			if err != nil {
				return nil, usageErr(stderr, "--timeout 需要 Go duration，例如 30s")
			}
			g.timeout = d
		case "idempotency-key":
			v, ok := next()
			if !ok {
				return nil, usageErr(stderr, "--idempotency-key 需要值")
			}
			g.idempotencyKey = v
		case "dry-run":
			g.dryRun = true
		case "gateway":
			g.gateway = true
		case "raw":
			g.raw = true
		case "pretty":
			g.pretty = true
		case "compact":
			g.pretty = false
		case "help", "h":
			out = append(out, "help")
			return out, exitOK
		default:
			// Not a global flag: let the command parser deal with it (and
			// complain about it if it does not know it).
			out = append(out, argv[i:]...)
			return out, exitOK
		}
	}
	return out, exitOK
}

func usageErr(stderr io.Writer, msg string) int {
	fmt.Fprintln(stderr, "用法错误: "+msg)
	return exitUsage
}

func splitFlag(a string) (name, value string, hasValue bool) {
	s := strings.TrimLeft(a, "-")
	if i := strings.Index(s, "="); i >= 0 {
		return s[:i], s[i+1:], true
	}
	return s, "", false
}

// pickCommand resolves "rules list" and "rules.list" to the same row, and
// reports an unknown command with the closest names instead of a stack trace.
func pickCommand(cs commandsList, args []string) (*command, []string, error) {
	if len(args) > 0 && args[0] == "invoke" {
		return invokeCommand(cs, args)
	}
	if len(args) == 0 {
		return nil, nil, fmt.Errorf("缺少子命令")
	}
	candidates := []string{args[0]}
	if len(args) > 1 && !strings.HasPrefix(args[1], "-") {
		candidates = append(candidates, args[0]+"."+args[1])
	}
	for i, name := range candidates {
		if c := cs.find(name); c != nil {
			consumed := i + 1
			return c, args[consumed:], nil
		}
	}
	return nil, nil, fmt.Errorf("未知子命令 %q，试试 `tpctl help`", strings.Join(args[:min(2, len(args))], " "))
}

// parseCommandFlags reads a command's flags.
//
// Global flags are accepted here too, not just before the command name: people
// write `tpctl rules list --raw` and `tpctl --raw rules list` interchangeably,
// and refusing the first spelling is a papercut with no upside.
func parseCommandFlags(cmd *command, args []string, g *globalFlags) (*invocation, error) {
	in := &invocation{values: map[string][]string{}}
	spec := map[string]flagSpec{}
	for _, f := range cmd.flags {
		spec[f.name] = f
		if f.def != "" && f.kind != "bool" {
			in.values[f.name] = []string{f.def}
		}
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			in.args = append(in.args, a)
			continue
		}
		name, value, hasValue := splitFlag(a)
		if isGlobalFlag(name) {
			consumed, err := applyGlobalFlag(name, value, hasValue, args, &i, g)
			if err != nil {
				return nil, err
			}
			_ = consumed
			continue
		}
		f, ok := spec[name]
		if !ok {
			return nil, fmt.Errorf("%s 不认识 --%s", cmd.name, name)
		}
		if f.kind == "bool" {
			if !hasValue {
				value = "true"
			}
			if _, err := strconv.ParseBool(value); err != nil {
				return nil, fmt.Errorf("--%s 需要 true/false", name)
			}
			in.values[name] = []string{value}
			continue
		}
		if !hasValue {
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--%s 需要值", name)
			}
			i++
			value = args[i]
		}
		in.values[name] = append(in.values[name], value)
	}
	return in, nil
}

// toValues keeps the query as url.Values, which is the same type with a
// different name; naming it here means the command table never has to import
// net/url just to describe a filter.
// isGlobalFlag reports whether a flag belongs to the program rather than to a
// command. Keeping one list means the two parsing paths cannot drift.
func isGlobalFlag(name string) bool {
	switch name {
	case "base-url", "token", "tenant", "timeout", "idempotency-key",
		"raw", "pretty", "compact", "gateway", "dry-run":
		return true
	}
	return false
}

// applyGlobalFlag sets one global flag found after the command name. `i` is the
// caller's loop index, advanced when the value is the next argument.
func applyGlobalFlag(name, value string, hasValue bool, args []string, i *int, g *globalFlags) (bool, error) {
	next := func() (string, error) {
		if hasValue {
			return value, nil
		}
		if *i+1 < len(args) {
			*i++
			return args[*i], nil
		}
		return "", fmt.Errorf("--%s 需要值", name)
	}
	switch name {
	case "base-url":
		v, err := next()
		if err != nil {
			return false, err
		}
		g.baseURL = v
		g.explicitBase = true
	case "token":
		v, err := next()
		if err != nil {
			return false, err
		}
		g.token = v
	case "tenant":
		v, err := next()
		if err != nil {
			return false, err
		}
		g.tenant = v
	case "timeout":
		v, err := next()
		if err != nil {
			return false, err
		}
		d, derr := time.ParseDuration(v)
		if derr != nil {
			return false, fmt.Errorf("--timeout 需要 Go duration，例如 30s")
		}
		g.timeout = d
	case "idempotency-key":
		v, err := next()
		if err != nil {
			return false, err
		}
		g.idempotencyKey = v
	case "dry-run":
		g.dryRun = true
	case "gateway":
		g.gateway = true
	case "raw":
		g.raw = true
	case "pretty":
		g.pretty = true
	case "compact":
		g.pretty = false
	}
	return true, nil
}

func toValues(q map[string][]string) url.Values {
	out := url.Values{}
	for k, v := range q {
		out[k] = v
	}
	return out
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ---------------------------------------------------------------------------
// Output
// ---------------------------------------------------------------------------

type envelope struct {
	OK             bool            `json:"ok"`
	Command        string          `json:"command"`
	RequestID      string          `json:"request_id,omitempty"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	HTTPStatus     int             `json:"http_status,omitempty"`
	ETag           string          `json:"etag,omitempty"`
	Data           json.RawMessage `json:"data,omitempty"`
	Error          *apiError       `json:"error,omitempty"`
}

func writeSuccess(w io.Writer, g globalFlags, command, requestID, idem string, resp *response) {
	if g.raw {
		w.Write(resp.body)
		if len(resp.body) > 0 && resp.body[len(resp.body)-1] != '\n' {
			fmt.Fprintln(w)
		}
		return
	}
	env := envelope{
		OK: true, Command: command, RequestID: requestID,
		IdempotencyKey: idem, HTTPStatus: resp.status, ETag: resp.etag,
	}
	if len(resp.body) > 0 {
		env.Data = json.RawMessage(resp.body)
	}
	writeJSON(w, env, g.pretty)
}

// writeVerdict reports a 200 response whose content means "no". Both halves
// are kept: the data says why, the error says which way to branch.
func writeVerdict(stdout, stderr io.Writer, g globalFlags, command, requestID string,
	resp *response, e *apiError) {
	env := envelope{
		OK: false, Command: command, RequestID: requestID,
		HTTPStatus: resp.status, Error: e,
	}
	if len(resp.body) > 0 {
		env.Data = json.RawMessage(resp.body)
	}
	writeJSON(stdout, env, g.pretty)
	if e.Message != "" {
		fmt.Fprintln(stderr, "错误: "+e.Message)
	}
	for _, f := range e.Fields {
		fmt.Fprintf(stderr, "  - %s (%s): %s\n", f.Field, f.Code, f.Message)
	}
}

func writeError(stdout, stderr io.Writer, g globalFlags, command, requestID string, e *apiError) {
	if e.Hint != "" {
		fmt.Fprintln(stderr, "提示: "+e.Hint)
	}
	env := envelope{
		OK: false, Command: command, RequestID: requestID, Error: e,
	}
	// Errors go to stdout as JSON so `tpctl ... | jq` works even when the
	// command failed; the human message also goes to stderr so an interactive
	// user sees it without piping.
	writeJSON(stdout, env, g.pretty)
	if e.Message != "" {
		fmt.Fprintln(stderr, "错误: "+e.Message)
	}
	for _, f := range e.Fields {
		fmt.Fprintf(stderr, "  - %s (%s): %s\n", f.Field, f.Code, f.Message)
	}
}

func writeJSON(w io.Writer, v any, pretty bool) {
	var raw []byte
	var err error
	if pretty {
		raw, err = json.MarshalIndent(v, "", "  ")
	} else {
		raw, err = json.Marshal(v)
	}
	if err != nil {
		fmt.Fprintln(w, `{"ok":false,"error":{"code":"encode","message":"结果无法序列化"}}`)
		return
	}
	w.Write(raw)
	fmt.Fprintln(w)
}

func printHelp(w io.Writer, args []string) {
	if len(args) > 1 && (args[1] == "room" || strings.HasPrefix(args[1], "room.")) {
		fmt.Fprint(w, roomHelp)
		return
	}
	cs := commands()
	if len(args) > 1 {
		if args[1] == "legacy" {
			printLegacy(w)
			return
		}
		if c := cs.find(strings.Join(args[1:], ".")); c != nil {
			printCommandHelp(w, c)
			return
		}
		var matches []*command
		for _, c := range cs {
			if strings.HasPrefix(c.name, args[1]+".") && !c.legacy {
				matches = append(matches, c)
			}
		}
		if len(matches) > 0 {
			sort.Slice(matches, func(i, j int) bool { return matches[i].name < matches[j].name })
			for _, c := range matches {
				fmt.Fprintf(w, "%-38s %s\n", strings.ReplaceAll(c.name, ".", " "), c.summary)
			}
			return
		}
	}
	fmt.Fprintf(w, `tpctl %s — ThingsPanel 命令行

机房监测: tpctl room --help
用法:
  tpctl [全局参数] <组> <动作> [参数] [--标志]

首次使用:
  tpctl login URL --name NAME --token-stdin
  tpctl context list | context use NAME | whoami | doctor | logout [NAME]
  tpctl capabilities --json | search 设备 | schema device.create | examples device.create
  tpctl device list --help

全局参数:
  --dry-run           离线检查业务命令，不发送请求，不校验服务端权限和资源状态
  --gateway           Linux Docker 网关（保存的登录环境自动启用），Mac 原生包设置 TPCTL_GATEWAY=mac
  --base-url URL      服务地址（默认 $TPCTL_BASE_URL 或 http://localhost:4000）
  --token TOKEN       访问令牌（默认 $TPCTL_TOKEN）
  --tenant ID         租户（默认 $TPCTL_TENANT）
  --timeout 30s       单次请求超时
  --idempotency-key K 写操作幂等键（原生设备写入必填）
  --raw               只输出服务端原始 JSON，不包信封
  --compact           单行 JSON

退出码:
  0 成功   2 用法错误   3 不存在   4 参数/校验失败
  5 无权限 6 冲突（版本/预览过期） 7 结果未知（可能已生效） 8 服务不可用

命令组:
  plugin、algorithm、market、node-red、mcp    插件与市场
  board、dashboard、dashboard-template、dashboard-market    看板与模板包
  user、role、permission、tenant    账号与权限
  schedule、automation、northbound    计划、事件及可选北向服务
  invoke TOOL [CLI 参数]    根据 MCP 工具名执行，写入需 --confirm
  invoke TOOL --arguments FILE    读取清单工具的 MCP 参数对象，- 表示标准输入
  rules      list get create update enable disable delete validate
             simulate preview check explain run runs
  runs       get
  bindings   list attach detach device template reconcile
  bundles    export preview import imports importGet
  alarms     list get ack transitions
  blueprints list preview instantiate
  device     原生设备，运行 tpctl device --help 查看全部动作
  template   原生接入模板
  group      原生分组
  operation  查询操作状态
  artifact   下载并校验文件
  asset、provider 原生文件资产与连接器目录
  兼容旧脚本的 V1 命令为 devices、device-templates、device-groups
  thingmodels list get versions version resources create update publish update-resources
  notifications list get send deliveries delivery plugins plugin instances instance
             groups group group-create group-update test grants grant-set
             instance-create instance-update instance-validate receipt-credential
             plugin-register plugin-update tenant-plugins tenant-instances tenant-instance

  tpctl legacy      旧命令（automations …）到新命令的映射表
  tpctl help <命令> 单个命令的参数说明
`, version)
}

func printCommandHelp(w io.Writer, c *command) {
	fmt.Fprintf(w, "tpctl %s — %s\n\n用法: tpctl %s", c.name, c.summary,
		strings.ReplaceAll(c.name, ".", " "))
	for _, a := range c.args {
		fmt.Fprintf(w, " <%s>", a)
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "接口: %s %s\n", c.method, c.path)
	if c.communityAPI && c.business == nil {
		fmt.Fprintln(w, "旧版 V1 接口，仅用于兼容已有脚本。新任务请查看 device、template、group。")
	}
	if c.requireIfMatch {
		fmt.Fprintln(w, "需要 --if-match 或 --if-match-file 提供读取时的强 ETag。")
	}
	if len(c.flags) > 0 {
		fmt.Fprintln(w, "\n标志:")
		sorted := append([]flagSpec{}, c.flags...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].name < sorted[j].name })
		for _, f := range sorted {
			def := ""
			if f.def != "" {
				def = "（默认 " + f.def + "）"
			}
			fmt.Fprintf(w, "  --%-16s %s%s\n", f.name, f.help, def)
		}
	}
	if c.optionalKey {
		fmt.Fprintln(w, "可选 --idempotency-key，超时后先核对安装实例。")
	} else if c.noIdempotency {
		fmt.Fprintln(w, "\n此写接口不保证幂等：超时后先查询结果，再决定是否重试。")
	} else if c.sideEffect {
		if c.nativeMetadata {
			fmt.Fprintln(w, "\n原生写入需要显式 --idempotency-key；结果未知时使用原键和原条件查询或重试。")
		} else {
			fmt.Fprintln(w, "\n这是会改变状态的命令：默认按“命令+请求体”推导幂等键，结果未知时先查询执行状态。")
		}
	}
}

func printLegacy(w io.Writer) {
	fmt.Fprint(w, `旧命令映射（脚本可以不改，也可以逐步迁移）

  tpctl automations create --file rule.json   →  tpctl rules create --file rule.json
  tpctl automations list                      →  tpctl rules list
  tpctl automations switch <id> [--off]       →  tpctl rules enable|disable <id>
  tpctl automations delete <id>               →  tpctl rules delete <id>

两者的请求、校验、幂等与错误码完全一致：旧名只是新名的一层壳，没有第二套实现。
区别只有一个——旧名不带新的可选参数（--version/--force/--preview-token），
需要这些能力时改用新名。
`)
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func macGateway() bool { return os.Getenv("TPCTL_GATEWAY") == "mac" }

func notificationRoute(path string) bool {
	return strings.HasPrefix(path, "/api/v2/notification") || strings.HasPrefix(path, "/api/v2/platform/notification-tenants/")
}

// The community gateway serves the SPA at /v1 and forwards only a subset
// of native resources at /api/v2. Never retry a write on a second route.
func needsCorePrefix(route string) bool {
	if strings.HasPrefix(route, "/v1/") {
		return true
	}
	if macGateway() || !strings.HasPrefix(route, "/api/v2/") {
		return false
	}
	resource, _, _ := strings.Cut(strings.TrimPrefix(route, "/api/v2/"), "/")
	switch resource {
	case "telemetry", "gateway-child-registrations", "device-number-validations", "device-statistics", "file-assets", "metadata-downloads", "metadata-operations", "processing-script-tests", "reading-exports":
		return true
	}
	return false
}
