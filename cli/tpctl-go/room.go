package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type roomSpec struct {
	NotifyPolicyID string  `json:"notifyPolicyId,omitempty"`
	NotifyRevision int     `json:"notifyRevision,omitempty"`
	Project        string  `json:"project"`
	Name           string  `json:"name"`
	Host           string  `json:"host"`
	Port           int     `json:"port"`
	Unit           int     `json:"unitId"`
	Threshold      float64 `json:"highTemperature"`
}

var roomExample = roomSpec{Project: "room-a", Name: "A 区机房", Host: "192.168.1.10", Port: 502, Unit: 1, Threshold: 30}

type roomState struct {
	AlarmMode            string `json:"alarmMode,omitempty"`
	AlarmLink            string `json:"alarmLinkId,omitempty"`
	PolicyEnabledVersion int    `json:"policyEnabledVersion,omitempty"`
	EnabledVersion       int    `json:"enabledVersion,omitempty"`
	NotifyPolicyID       string `json:"notifyPolicyId,omitempty"`
	NotifyRevision       int    `json:"notifyRevision,omitempty"`
	Digest               string `json:"digest"`
	Model                string `json:"modelId,omitempty"`
	Revision             int    `json:"revision,omitempty"`
	Template             string `json:"templateId,omitempty"`
	Device               string `json:"deviceId,omitempty"`
	Alarm                string `json:"alarmId,omitempty"`
	Dashboard            string `json:"dashboardId,omitempty"`
	Pending              string `json:"pending,omitempty"`
}
type roomJob struct {
	mode, episode string
	confirm       bool
	events        []roomNotificationEvent
	spec          roomSpec
	state         roomState
	path          string
	c             *client
	apply         bool
	stage         string
	samples       []map[string]roomReading
	changes       []string
}

func roomFail(msg string) *apiError {
	return &apiError{Code: "room_check", ExitCode: exitInvalid, Message: msg}
}
func roomHash(v any) string { b, _ := json.Marshal(v); return fmt.Sprintf("%x", sha256.Sum256(b)) }
func parseRoom(raw []byte) (roomSpec, error) {
	var s roomSpec
	var obj map[string]json.RawMessage
	if len(raw) > 65536 || validateUniqueJSON(json.NewDecoder(bytes.NewReader(raw))) != nil || json.Unmarshal(raw, &obj) != nil || (len(obj) != 6 && (len(obj) != 8 || obj["notifyPolicyId"] == nil || obj["notifyRevision"] == nil)) {
		return s, fmt.Errorf("项目需要六个基础字段，可附带通知组和修订，见 tpctl room init")
	}
	for _, name := range []string{"project", "name", "host", "port", "unitId", "highTemperature"} {
		if obj[name] == nil {
			return s, fmt.Errorf("项目缺少 %s", name)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&s) != nil || dec.Decode(new(any)) != io.EOF {
		return s, fmt.Errorf("需要单个 room JSON 对象，见 tpctl examples room.apply")
	}
	if len(obj) == 8 && (!roomID.MatchString(s.NotifyPolicyID) || s.NotifyRevision < 1) {
		return s, fmt.Errorf("通知组需有效 notifyPolicyId 和正整数 notifyRevision")
	}
	ip, err := netip.ParseAddr(s.Host)
	if err != nil || !ip.Is4() || !ip.IsPrivate() || !regexp.MustCompile("^[a-z][a-z0-9-]{2,31}$").MatchString(s.Project) || strings.TrimSpace(s.Name) == "" || len([]rune(s.Name)) > 40 || strings.ContainsAny(s.Name, "\r\n\t") || s.Port < 1 || s.Port > 65535 || s.Unit < 1 || s.Unit > 247 || s.Threshold <= 0 || s.Threshold > 100 {
		return s, fmt.Errorf("检查 project（小写字母开头，3–32 位字母数字或连字符）、名称、授权私网 IPv4、端口、站号 1–247 和高温阈值 (0,100]")
	}
	return s, nil
}

const roomHelp = "tpctl room plan|apply|verify|arm|rollback|events --file room.json [--confirm] [--episode ID]\n使用社区统一入口，首次用 tpctl room init > room.json，替换示例地址。plan 离线，apply 需要 --confirm，verify 只读。保留同目录 .state.json 用于恢复。arm 启用单设备告警，rollback 停用本项目启用的规则，两者默认联网预览，写入须 --confirm。events --episode ID 核对触发与恢复。\n"

func runRoom(args []string, g globalFlags, out, errOut io.Writer) int {
	enc := json.NewEncoder(out)
	if len(args) == 2 && args[1] == "init" {
		enc.SetIndent("", "  ")
		enc.Encode(roomExample)
		return 0
	}
	if len(args) < 2 || args[1] == "--help" {
		fmt.Fprint(out, roomHelp)
		return 0
	}
	j := roomJob{stage: "input", changes: []string{}}
	mode := args[1]
	j.mode = mode
	finish := func(e *apiError) int {
		result := map[string]any{"ok": e == nil, "command": "room." + mode, "stage": j.stage, "resources": j.state, "changes": j.changes, "samples": j.samples}
		if mode == "arm" || mode == "rollback" {
			result["notificationConfigured"] = j.state.NotifyPolicyID != ""
			if j.state.Alarm != "" {
				result["alarm"] = roomObject{"name": j.spec.Name + " 高温", "deviceId": j.state.Device, "condition": "temperature > threshold", "recovery": "temperature <= threshold", "threshold": j.spec.Threshold, "unit": "℃", "notifyPolicyId": j.state.NotifyPolicyID, "notifyRevision": j.state.NotifyRevision}
			}
		}
		if j.events != nil {
			result["events"] = j.events
		}
		if e != nil {
			result["error"] = e
		}
		enc.Encode(result)
		if e != nil {
			return e.ExitCode
		}
		return 0
	}
	var file string
	var confirm bool
	for i := 2; i < len(args); i++ {
		switch args[i] {
		case "--file":
			if file != "" || i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return usageErr(errOut, roomHelp)
			}
			i++
			file = args[i]
		case "--episode":
			if mode != "events" || i+1 >= len(args) || j.episode != "" {
				return usageErr(errOut, roomHelp)
			}
			i++
			j.episode = args[i]
		case "--confirm":
			confirm = true
		case "--dry-run":
			g.dryRun = true
		default:
			return usageErr(errOut, roomHelp)
		}
	}
	if file == "" || (mode != "plan" && mode != "apply" && mode != "verify" && mode != "arm" && mode != "rollback" && mode != "events") {
		return usageErr(errOut, roomHelp)
	}
	if mode == "events" && !roomID.MatchString(j.episode) {
		return usageErr(errOut, roomHelp)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return finish(roomFail("无法读取项目文件"))
	}
	s, err := parseRoom(raw)
	if err != nil {
		return finish(roomFail(err.Error()))
	}
	j.spec = s
	j.path = file + ".state.json"
	if g.dryRun && (mode == "rollback" || mode == "arm" || mode == "events") {
		enc.Encode(roomObject{"ok": true, "offline": true, "operation": mode, "requires_confirmation": mode != "events"})
		return 0
	}

	if mode == "plan" || g.dryRun {
		enc.Encode(map[string]any{"ok": true, "offline": true, "project": s, "steps": []string{"tenant", "Modbus TCP 1.0.2", "model.create", "model.publish", "template.create", "device.create", "readings × 2", "alarm.disabled (event-only policy on newer servers)", "threshold automation validated (created only on confirmed arm)", "dashboard.bind"}, "fc03": []int{140, 450, 913}, "state": j.path, "requires_confirmation": true})
		return 0
	}
	if code, handled := runContext(args, &g, out, errOut); handled {
		return code
	}
	j.apply = mode == "apply"
	j.confirm = confirm
	writing := j.apply || ((mode == "arm" || mode == "rollback") && confirm)
	if !validNativeBaseURL(g.baseURL) || g.token == "" || g.tenant != "" {
		return finish(roomFail("请用租户身份登录社区统一入口，禁止指定 tenant"))
	}
	if writing {
		v := os.Getenv("TPCTL_READ_ONLY")
		if !confirm || (v != "" && v != "0" && v != "false") {
			return finish(&apiError{Code: "approval_required", ExitCode: exitDenied, Message: "检查计划后传 --confirm，且须允许写入"})
		}
	}
	if mode != "rollback" && mode != "events" && (os.Getenv("TPCTL_AUX_BASE_URL") != strings.TrimRight(g.baseURL, "/") || os.Getenv("TPCTL_THINGSVIS_TOKEN") == "") {
		return finish(roomFail("请为同一入口配置 TPCTL_AUX_BASE_URL 和 TPCTL_THINGSVIS_TOKEN"))
	}
	j.c = newClient(g.baseURL, g.token, "", g.timeout)
	if writing {
		lock := j.path + ".lock"
		f, e := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			if os.IsExist(e) {
				j.stage = "lock"
				return finish(&apiError{Code: "project_locked", ExitCode: exitConflict, Message: "项目正在执行。若进程已退出，先核对远端状态再清理遗留锁"})
			}
			return finish(roomFail("无法在项目目录创建锁文件"))
		}
		f.Close()
		defer os.Remove(lock)
	}
	return finish(j.execute())
}
func (j *roomJob) save() *apiError {
	f, err := os.CreateTemp(filepath.Dir(j.path), ".room-*")
	if err == nil {
		defer os.Remove(f.Name())
		err = json.NewEncoder(f).Encode(j.state)
		if err == nil {
			err = f.Sync()
		}
		if e := f.Close(); err == nil {
			err = e
		}
		if err == nil {
			err = os.Rename(f.Name(), j.path)
		}
	}
	if err != nil {
		return roomFail("状态写入失败，先对照输出核实远端资源")
	}
	return nil
}
func (j *roomJob) commit(stage string) *apiError {
	j.changes = append(j.changes, stage)
	j.state.Pending = ""
	return j.save()
}
func (j *roomJob) key(stage string) string { return "room-" + j.state.Digest[:32] + "-" + stage }
func (j *roomJob) execute() *apiError {
	s := j.spec
	st := &j.state
	j.stage = "tenant"
	cc := *j.c
	cc.communityAPI = true
	r, e := cc.call("GET", "/api/v1/user/tenant/id", nil, nil, "", newRequestID())
	if e != nil {
		return e
	}
	var tenant struct {
		Code int
		Data string
	}
	if json.Unmarshal(r.body, &tenant) != nil || tenant.Code != 200 || tenant.Data == "" {
		return roomFail("无法确定租户")
	}
	digest := roomHash([]any{"room-v1", j.c.baseURL, tenant.Data, s})
	j.stage = "state"
	raw, err := os.ReadFile(j.path)
	if os.IsNotExist(err) && j.apply {
		// A missing state file must not turn a rerun into another dashboard.
		var found struct {
			Items []struct{ Name string }
			Total *int
		}
		if e = j.request("thing-models", url.Values{"query": {s.Name + " 物模型"}, "pageSize": {"100"}}, nil, &found); e != nil {
			return e
		}
		if found.Total == nil || *found.Total > len(found.Items) {
			return roomFail("无法确认物模型名称是否唯一")
		}
		for _, model := range found.Items {
			if model.Name == s.Name+" 物模型" {
				return &apiError{Code: "project_exists", ExitCode: exitConflict, Message: "同名物模型已存在，请恢复原项目及状态文件，或使用新的项目名称"}
			}
		}
		st.NotifyPolicyID, st.NotifyRevision = s.NotifyPolicyID, s.NotifyRevision
		st.Digest = digest
		if e = j.save(); e != nil {
			return e
		}
	} else if err != nil || json.Unmarshal(raw, st) != nil || st.Digest != digest || st.NotifyPolicyID != s.NotifyPolicyID || st.NotifyRevision != s.NotifyRevision || st.EnabledVersion < 0 || st.PolicyEnabledVersion < 0 {
		*st = roomState{}
		return roomFail("未找到相符状态或项目、入口、租户已变更，禁止覆盖")
	}
	for _, id := range []string{st.Model, st.Template, st.Device, st.Alarm, st.AlarmLink, st.Dashboard} {
		if id != "" && !roomID.MatchString(id) {
			return roomFail("无效资源 ID")
		}
	}
	if (st.AlarmMode != "" && st.AlarmMode != roomEventMode && st.AlarmMode != roomDetectorMode) || (st.AlarmMode != roomEventMode && (st.AlarmLink != "" || st.PolicyEnabledVersion != 0)) || (st.AlarmLink != "" && st.Alarm == "") || (st.AlarmMode == roomEventMode && st.EnabledVersion != 0 && (st.AlarmLink == "" || st.PolicyEnabledVersion == 0)) {
		return roomFail("事件告警状态不完整")
	}
	if (st.Model == "" && st.Revision != 0) || (st.Template != "" && st.Revision != 1) || (st.Device != "" && st.Template == "") || (st.Alarm != "" && st.Device == "") || (st.Dashboard != "" && st.Alarm == "") {
		return roomFail("状态文件不完整，请从可信备份恢复")
	}
	if j.mode == "rollback" {
		return j.rollback(j.confirm)
	}
	if j.mode == "events" {
		j.stage = "events"
		core := *j.c
		core.baseURL += "/automation-core"
		j.events, e = roomNotificationEvents(&core, st.Alarm, st.Device, j.episode)
		if e != nil {
			return e
		}
		for i := range j.events {
			if err := j.events[i].resolveReceipt(j.c); err != nil {
				return err
			}
		}
		return nil
	}
	if st.Pending != "" {
		return roomFail("上次大屏创建结果未知，先核查大屏，禁止重复创建")
	}
	if !j.apply && (st.Model == "" || st.Revision == 0 || st.Template == "" || st.Device == "" || st.Alarm == "" || st.Dashboard == "") {
		return roomFail("项目尚未完成，请核查后用原文件继续 apply")
	}
	if e = j.checkGroup(); e != nil {
		return e
	}
	if e = j.resources(); e != nil {
		return e
	}
	j.stage = "readings"
	if e = j.observe(); e != nil {
		return e
	}
	j.stage = "alarm"
	core := *j.c
	core.baseURL += "/automation-core"
	if st.AlarmMode == "" && st.Alarm == "" && j.apply {
		required, ae := roomEventRequired(&core, s.Name+" 高温", st.Device, s.Threshold, st.NotifyPolicyID)
		if ae != nil {
			return ae
		}
		st.AlarmMode = roomDetectorMode
		if required {
			st.AlarmMode = roomEventMode
		}
		if e = j.save(); e != nil {
			return e
		}
	}
	if st.AlarmMode == roomEventMode {
		if e = j.checkEventGroup(); e != nil {
			return e
		}
		if st.EnabledVersion > 0 {
			e = j.eventActive(&core)
		} else {
			e = j.ensureEventDraft(&core)
		}
		if e != nil {
			return e
		}
	} else if st.EnabledVersion > 0 {
		if e = j.activeRule(&core); e != nil {
			return e
		}
	} else {
		alarm, ae := roomAlarmEnsureWithNotify(&core, s.Name+" 高温", st.Device, s.Threshold, j.key("alarm"), st.Alarm, st.NotifyPolicyID, st.NotifyRevision)
		if st.Alarm == "" && alarm != "" {
			st.Alarm = alarm
			if e = j.commit("alarm"); e != nil {
				return e
			}
		}
		if ae != nil {
			return ae
		}
	}
	j.stage = "dashboard"
	if st.Dashboard == "" {
		st.Pending = "dashboard"
		if e = j.save(); e != nil {
			return e
		}
		id, de := roomDashboardCreate(j.c, "auto", st.Device, s.Name)
		if id != "" {
			st.Dashboard = id
			if e = j.commit("dashboard"); e != nil {
				return e
			}
		}
		if de != nil {
			if id == "" && (de.HTTPStatus == 401 || de.HTTPStatus == 403) {
				st.Pending = ""
				if e = j.save(); e != nil {
					return e
				}
			}
			return de
		}
		if id == "" {
			return roomFail("大屏 ID 未确认")
		}
	}
	if e = roomDashboardVerify(j.c, st.Dashboard, st.Device); e != nil {
		return e
	}
	if j.mode == "arm" {
		if st.AlarmMode == roomEventMode {
			return j.armEvent(&core)
		}
		return j.arm(&core)
	}
	j.stage = "verified"
	return nil
}
