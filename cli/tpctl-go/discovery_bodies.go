package main

import "encoding/json"

// The alarm example has no outbound action and stays disabled on creation.
// Validation and creation share the same definition.
const roomAlarmDefinition = `{
 "kind":"alarm_policy","scope":"device","mode":"single",
 "trigger":{"groups":[{"conditions":[{"source":"self","signal":"telemetry","key":"temperature","operator":">","value":"35","unit":"℃"}]}]},
 "recovery":{"groups":[{"conditions":[{"source":"self","signal":"telemetry","key":"temperature","operator":"<","value":"33","unit":"℃"}]}]},
 "targets":{"device_ids":["{deviceID}"]},"freshness":{"max_age":"10m","max_gap":"10m"},
 "alarm":{"sources":["detector"],"level":"H"},"steps":[]
}`

const ruleDefinitionSchema = `{"type":"object","properties":{
 "kind":{"enum":["automation","scene","alarm_policy"]},
 "mode":{"enum":["single","restart","queued","parallel"]},
 "scope":{"enum":["device","rule"]},
 "trigger":{"type":"object"},"targets":{"type":"object"},"steps":{"type":"array"},
 "alarm":{"type":"object","required":["sources"],"properties":{"sources":{"type":"array","minItems":1,"items":{"enum":["detector","event"]}}}}
}}`

var groupMembersBody = discoveryBody{
	json.RawMessage(`{"type":"object","required":["deviceIds","expectedGroupVersion"],"properties":{"deviceIds":{"type":"array","minItems":1,"maxItems":100,"items":{"type":"string","format":"uuid"}},"expectedGroupVersion":{"type":"integer","minimum":1}}}`),
	json.RawMessage(`{"deviceIds":["{deviceID}"],"expectedGroupVersion":1}`),
	"替换设备 UUID，并用 group get 查询当前分组版本替换示例值。",
}

// Sanitized Modbus TCP 1.0.2 template. Model and connector IDs belong to the target instance.
const roomTemplate = `{
 "name":"机房环境仪 Modbus TCP",
 "configuration":{
  "deviceKind":"standalone","model":{"modelId":"{modelID}","publishedRevision":1},
  "access":{
   "mode":"protocol_connector","protocol":"MODBUS_TCP","connectionDirection":"platform_to_device",
   "providerId":"{providerID}","providerVersion":"1.0.2","schemaDigest":"0000000000000000000000000000000000000000000000000000000000000000","serviceInstanceId":null,
   "onlinePolicy":{"mode":"activity","timeoutSeconds":60},"credentialPolicy":{"kind":"none","autoRegister":false},
   "parameters":{"CommandRawList":[
    {"DataType":"uint16","Interval":10,"Quantity":1,"Endianess":"BIG","FunctionCode":3,"EquationListStr":"temperature*0.1","StartingAddress":140,"DecimalPlacesListStr":"","DataIdentifierListStr":"temperature"},
    {"DataType":"uint16","Interval":10,"Quantity":1,"Endianess":"BIG","FunctionCode":3,"EquationListStr":"humidity*0.1","StartingAddress":450,"DecimalPlacesListStr":"","DataIdentifierListStr":"humidity"},
    {"DataType":"uint16","Interval":10,"Quantity":1,"Endianess":"BIG","FunctionCode":3,"EquationListStr":"","StartingAddress":913,"DecimalPlacesListStr":"","DataIdentifierListStr":"pressure"}
   ]}
  },
  "topicMappings":[],"processingScripts":[],"customFieldDefinitions":[]
 }
}`

// Examples are templates, never credentials or deployable identifiers.
var requestExamples = map[string]json.RawMessage{
	"device.validate-number":   json.RawMessage(`{"deviceNumber":"ROOM-ENV-001"}`),
	"device.cancel-command":    json.RawMessage(`{"reason":"撤销尚未执行的测试指令"}`),
	"device.execute":           json.RawMessage(`{"identifier":"{commandIdentifier}","snapshotId":"{snapshotID}","parameters":{}}`),
	"device.credential-create": json.RawMessage(`{"kind":"token"}`),
	"device.credential-revoke": json.RawMessage(`{"expectedDeviceVersion":1,"reason":"停用旧凭据"}`),
	"device.credential-rotate": json.RawMessage(`{"replacementCredentialId":"{credentialID}","expectedDeviceVersion":1,"overlapSeconds":0}`),
	"device.debug-start":       json.RawMessage(`{"durationSeconds":60,"level":"info"}`),
	"device.export-readings":   json.RawMessage(`{"kind":"telemetry","identifiers":["temperature","humidity","pressure"],"from":"{startRFC3339}","to":"{endRFC3339}","format":"csv","aggregation":"raw","window":null}`),
	"device.simulate":          json.RawMessage(`{"sessionId":"{sessionID}","messageCount":1}`),
	"device.simulator-start":   json.RawMessage(`{"profileVersion":1,"ttlSeconds":60}`),
	"device.simulator-update":  json.RawMessage(`{"kind":"telemetry","payload":{"temperature":24},"topicPurpose":"telemetry","intervalSeconds":10,"messageLimit":2}`),
	"template.copy":            json.RawMessage(`{"name":"机房环境仪副本"}`),
	"template.test-script":     json.RawMessage(`{"templateId":null,"topic":"telemetry","input":"{}","script":{"id":"{itemUUID}","name":"透传","description":null,"phase":"telemetry_up","language":"lua","entrypoint":"encodeInp","content":"function encodeInp(input) return input end","enabled":true,"lastSampleInput":null}}`),
	"rules.simulate":           json.RawMessage(`{"samples":[{"at":"0s","device_id":"{deviceID}","signal":"telemetry","key":"temperature","value":"36"}]}`),
}

func init() {
	var tpl struct {
		Configuration json.RawMessage `json:"configuration"`
	}
	if err := json.Unmarshal([]byte(roomTemplate), &tpl); err != nil {
		panic(err)
	}
	requestExamples["template.validate"] = tpl.Configuration
	for _, name := range []string{"rules.preview", "rules.check"} {
		discoveryBodies[name] = discoveryBodies["rules.validate"]
	}
	discoveryBodies["rules.update"] = discoveryBody{json.RawMessage(`{"type":"object","required":["name","definition"],"properties":{"name":{"type":"string"},"definition":` + ruleDefinitionSchema + `}}`), json.RawMessage(`{"name":"机房高温告警","definition":` + roomAlarmDefinition + `}`), "先 rules preview，使用返回的 baseVersion 和 token。"}
}

func init() {
	for _, name := range []string{"bundles.import", "bundles.preview"} {
		discoveryBodies[name] = discoveryBody{
			json.RawMessage(`{"type":"object","required":["contractVersion","bundleKey","version","contentHash","resources","dependencies","security"],"properties":{"resources":{"type":"object","required":["rules"]}}}`),
			json.RawMessage(`{"contractVersion":"{contractVersion}","bundleKey":"{bundleKey}","version":"{version}","contentHash":"{exportedHash}","resources":{"rules":[]},"dependencies":{},"security":{}}`),
			"示例仅标识结构。用 bundles export --raw 导出实际资源包，保留原始内容与哈希，先 preview 再 import。"}
	}
	for _, row := range []struct{ name, required, example string }{
		{"devices.create", `["name"]`, `{"name":"机房仪表"}`},
		{"devices.update", `["id"]`, `{"id":"{deviceID}","name":"机房仪表"}`},
		{"device-groups.create", `["name"]`, `{"name":"机房"}`},
		{"device-groups.update", `["id","parent_id","name"]`, `{"id":"{groupID}","parent_id":"{parentID}","name":"机房"}`},
		{"device-templates.create", `["name","device_type"]`, `{"name":"机房环境仪","device_type":"1"}`},
		{"device-templates.update", `["id"]`, `{"id":"{configID}","name":"机房环境仪"}`},
	} {
		discoveryBodies[row.name] = discoveryBody{json.RawMessage(`{"type":"object","required":` + row.required + `}`), json.RawMessage(row.example), "仅供已有 V1 脚本迁移参考。新接入请用原生单数命令。"}
	}
}
