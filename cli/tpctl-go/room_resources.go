package main

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"
)

type roomObject = map[string]any
type roomProvider struct {
	ID, Version, SchemaDigest string
	Protocols, DeviceKinds    []string
	ConfigurationSchema       struct {
		Direction string `json:"x-connection-direction"`
	}
}

var roomPoints = []struct {
	key, name, unit string
	address         int
	expr            string
}{
	{"temperature", "温度", "℃", 140, "temperature*0.1"},
	{"humidity", "相对湿度", "%", 450, "humidity*0.1"},
	{"pressure", "大气压力", "hPa", 913, ""},
}

func roomModel(name string) roomObject {
	fields := []roomObject{}
	for _, p := range roomPoints {
		fields = append(fields, roomObject{
			"kind": "TELEMETRY", "identifier": p.key, "nameI18n": roomObject{"default": p.name},
			"unit": p.unit, "valueType": roomObject{"kind": "NUMBER"},
			"access": roomObject{"read": true, "write": false, "observe": false},
		})
	}
	return roomObject{"name": name, "fields": fields}
}

func roomConfig(p roomProvider, s roomState) roomObject {
	regs := []roomObject{}
	for _, pt := range roomPoints {
		regs = append(regs, roomObject{
			"DataType": "uint16", "Interval": 10, "Quantity": 1, "Endianess": "BIG",
			"FunctionCode": 3, "EquationListStr": pt.expr, "StartingAddress": pt.address,
			"DecimalPlacesListStr": "", "DataIdentifierListStr": pt.key,
		})
	}
	return roomObject{
		"model": roomObject{"modelId": s.Model, "publishedRevision": s.Revision},
		"access": roomObject{
			"mode": "protocol_connector", "protocol": "MODBUS_TCP",
			"parameters": roomObject{"CommandRawList": regs},
			"providerId": p.ID, "providerVersion": p.Version, "schemaDigest": p.SchemaDigest,
			"onlinePolicy":      roomObject{"mode": "activity", "timeoutSeconds": 60},
			"credentialPolicy":  roomObject{"kind": "none", "autoRegister": false},
			"serviceInstanceId": nil, "connectionDirection": "platform_to_device",
		},
		"deviceKind": "standalone", "topicMappings": []any{}, "processingScripts": []any{}, "customFieldDefinitions": []any{},
	}
}

// Native device endpoints wrap their payload in data. Thing model APIs return it directly.
func (j *roomJob) request(path string, q url.Values, body, out any) *apiError {
	method, key := "GET", ""
	if body != nil {
		if !j.apply {
			return roomFail("只读模式禁止写入")
		}
		method, key = "POST", j.key(j.stage)
	}
	r, e := j.c.call(method, "/api/v2/"+path, q, body, key, newRequestID())
	if e != nil {
		return e
	}
	raw := r.body
	if !strings.HasPrefix(path, "thing-model") {
		var wrapped struct{ Data json.RawMessage }
		if json.Unmarshal(raw, &wrapped) != nil || len(wrapped.Data) == 0 {
			return roomFail("原生服务未返回 data")
		}
		raw = wrapped.Data
	}
	if json.Unmarshal(raw, out) != nil {
		return roomFail("返回内容与接口不符，请先核对资源")
	}
	return nil
}
func (j *roomJob) resources() *apiError {
	s := j.spec
	st := &j.state
	j.stage = "provider"
	var list struct{ Items []roomProvider }
	if e := j.request("connection-providers", url.Values{"pageSize": {"100"}}, nil, &list); e != nil {
		return e
	}
	var provider roomProvider
	for _, p := range list.Items {
		if slices.Contains(p.Protocols, "MODBUS_TCP") && slices.Contains(p.DeviceKinds, "standalone") && p.ConfigurationSchema.Direction == "platform_to_device" && p.Version == "1.0.2" {
			if provider.ID != "" {
				return roomFail("存在多个相同版本的连接器")
			}
			provider = p
		}
	}
	if provider.ID == "" || provider.SchemaDigest == "" {
		return roomFail("未找到 Modbus TCP 1.0.2 主动采集连接器，请先确认安装、租户及目标授权")
	}
	name := s.Name + " 物模型"
	if st.Model == "" {
		j.stage = "model"
		var res struct{ ModelID string }
		if e := j.request("thing-model-commands/create", nil, roomObject{"model": roomModel(name)}, &res); e != nil {
			return e
		}
		if !roomID.MatchString(res.ModelID) {
			return roomFail("创建后未取得物模型 ID")
		}
		st.Model = res.ModelID
		if e := j.commit(j.stage); e != nil {
			return e
		}
	}
	j.stage = "model-check"
	var model struct {
		ModelID                          string
		DraftRevision, PublishedRevision int
		Draft                            struct{ Name string }
	}
	if e := j.request("thing-models/"+st.Model, nil, nil, &model); e != nil {
		return e
	}
	if model.ModelID != st.Model || model.Draft.Name != name || model.DraftRevision != 1 {
		return roomFail("物模型与初始草稿不符，请核对版本")
	}
	if st.Revision == 0 {
		j.stage = "publish"
		if model.PublishedRevision == 0 {
			var res struct{ PublishedRevision int }
			if e := j.request("thing-model-commands/publish", nil, roomObject{"modelID": st.Model, "expectedDraftRevision": model.DraftRevision, "changelog": "机房三项环境遥测"}, &res); e != nil {
				return e
			}
			model.PublishedRevision = res.PublishedRevision
		}
		if model.PublishedRevision != 1 {
			return roomFail("未确认首次发布")
		}
		st.Revision = model.PublishedRevision
		if e := j.commit(j.stage); e != nil {
			return e
		}
	} else if model.PublishedRevision != st.Revision {
		return roomFail("物模型已变更")
	}
	config := roomConfig(provider, *st)
	templateName := s.Name + " 接入模板"
	if st.Template == "" {
		j.stage = "template"
		var res struct{ ID string }
		if e := j.request("device-access-templates", nil, roomObject{"name": templateName, "configuration": config}, &res); e != nil {
			return e
		}
		if !roomID.MatchString(res.ID) {
			return roomFail("未取得接入模板 ID")
		}
		st.Template = res.ID
		if e := j.commit(j.stage); e != nil {
			return e
		}
	}
	j.stage = "template-check"
	var tmpl struct {
		Name, ID      string
		Configuration roomObject
	}
	if e := j.request("device-access-templates/"+st.Template, nil, nil, &tmpl); e != nil {
		return e
	}
	if tmpl.ID != st.Template || tmpl.Name != templateName || roomHash(tmpl.Configuration) != roomHash(config) {
		return roomFail("模板、物模型或采集配置与项目不符")
	}
	if st.Device == "" {
		j.stage = "device"
		var res struct{ ID string }
		params := roomObject{"host": s.Host, "port": s.Port, "unitId": s.Unit}
		if e := j.request("devices", nil, roomObject{"name": s.Name, "deviceKind": "standalone", "initialAdministrativeState": "enabled", "templateId": st.Template, "deviceParameters": params}, &res); e != nil {
			return e
		}
		if !roomID.MatchString(res.ID) {
			return roomFail("未取得设备 ID")
		}
		st.Device = res.ID
		if e := j.commit(j.stage); e != nil {
			return e
		}
	}
	j.stage = "device-check"
	var dev struct{ ID, Name, TemplateID, AdministrativeState string }
	if e := j.request("devices/"+st.Device, nil, nil, &dev); e != nil {
		return e
	}
	if dev.ID != st.Device || dev.Name != s.Name || dev.TemplateID != st.Template || dev.AdministrativeState != "enabled" {
		return roomFail("设备名称、模板引用或启用状态已变更")
	}
	return nil
}

type roomReading struct {
	DeviceID   string    `json:"deviceId"`
	Identifier string    `json:"identifier"`
	Value      *float64  `json:"value"`
	Observed   time.Time `json:"observedAt"`
}

func roomSample(items []roomReading, id string, now time.Time, last map[string]roomReading) map[string]roomReading {
	sample := map[string]roomReading{}
	for _, v := range items {
		if v.DeviceID == id && v.Value != nil && now.Sub(v.Observed) < time.Minute && v.Observed.Before(now.Add(5*time.Second)) && v.Observed.After(last[v.Identifier].Observed) {
			sample[v.Identifier] = v
		}
	}
	for _, p := range roomPoints {
		if sample[p.key].Value == nil {
			return nil
		}
	}
	return sample
}
func (j *roomJob) observe() *apiError {
	var last map[string]roomReading
	for end := time.Now().Add(110 * time.Second); time.Now().Before(end); time.Sleep(3 * time.Second) {
		var rows struct{ Items []roomReading }
		e := j.request("devices/"+j.state.Device+"/readings", url.Values{"latestOnly": {"true"}}, nil, &rows)
		if e != nil {
			if e.ExitCode == exitUnavailable {
				continue
			}
			return e
		}
		sample := roomSample(rows.Items, j.state.Device, time.Now(), last)
		if sample != nil {
			j.samples = append(j.samples, sample)
			if last != nil {
				return nil
			}
			last = sample
		}
	}
	return &apiError{Code: "telemetry_timeout", ExitCode: exitUnavailable, Message: "三项遥测未全部刷新，请检查目标授权、站号和设备诊断后用原项目续跑", Retryable: true}
}
