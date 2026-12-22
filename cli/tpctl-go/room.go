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
	Project   string  `json:"project"`
	Name      string  `json:"name"`
	Host      string  `json:"host"`
	Port      int     `json:"port"`
	Unit      int     `json:"unitId"`
	Threshold float64 `json:"highTemperature"`
}

var roomExample = roomSpec{"room-a", "A 区机房", "192.168.1.10", 502, 1, 30}

type roomState struct {
	Digest    string `json:"digest"`
	Model     string `json:"modelId,omitempty"`
	Revision  int    `json:"revision,omitempty"`
	Template  string `json:"templateId,omitempty"`
	Device    string `json:"deviceId,omitempty"`
	Alarm     string `json:"alarmId,omitempty"`
	Dashboard string `json:"dashboardId,omitempty"`
	Pending   string `json:"pending,omitempty"`
}
type roomJob struct {
	spec    roomSpec
	state   roomState
	path    string
	c       *client
	apply   bool
	stage   string
	samples []map[string]roomReading
	changes []string
}

func roomFail(msg string) *apiError {
	return &apiError{Code: "room_check", ExitCode: exitInvalid, Message: msg}
}
func roomHash(v any) string { b, _ := json.Marshal(v); return fmt.Sprintf("%x", sha256.Sum256(b)) }
func parseRoom(raw []byte) (roomSpec, error) {
	var s roomSpec
	var obj map[string]json.RawMessage
	if len(raw) > 65536 || validateUniqueJSON(json.NewDecoder(bytes.NewReader(raw))) != nil || json.Unmarshal(raw, &obj) != nil || len(obj) != 6 {
		return s, fmt.Errorf("项目需要六个不重复的字段，见 tpctl room init")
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
	ip, err := netip.ParseAddr(s.Host)
	if err != nil || !ip.Is4() || !ip.IsPrivate() || !regexp.MustCompile("^[a-z][a-z0-9-]{2,31}$").MatchString(s.Project) || strings.TrimSpace(s.Name) == "" || len([]rune(s.Name)) > 40 || strings.ContainsAny(s.Name, "\r\n\t") || s.Port < 1 || s.Port > 65535 || s.Unit < 1 || s.Unit > 247 || s.Threshold <= 0 || s.Threshold > 100 {
		return s, fmt.Errorf("检查 project（小写字母开头，3–32 位字母数字或连字符）、名称、授权私网 IPv4、端口、站号 1–247 和高温阈值 (0,100]")
	}
	return s, nil
}

const roomHelp = "tpctl room plan|apply|verify --file room.json [--confirm]\n使用社区统一入口，首次用 tpctl room init > room.json，替换示例地址。plan 离线，apply 需要 --confirm，verify 只读。保留同目录 .state.json 用于恢复。\n"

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
	finish := func(e *apiError) int {
		result := map[string]any{"ok": e == nil, "command": "room." + mode, "stage": j.stage, "resources": j.state, "changes": j.changes, "samples": j.samples}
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
		case "--confirm":
			confirm = true
		case "--dry-run":
			g.dryRun = true
		default:
			return usageErr(errOut, roomHelp)
		}
	}
	if file == "" || (mode != "plan" && mode != "apply" && mode != "verify") {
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
	if mode == "plan" || g.dryRun {
		enc.Encode(map[string]any{"ok": true, "offline": true, "project": s, "steps": []string{"tenant", "Modbus TCP 1.0.2", "model.create", "model.publish", "template.create", "device.create", "readings × 2", "alarm.disabled", "dashboard.bind"}, "fc03": []int{140, 450, 913}, "state": j.path, "requires_confirmation": true})
		return 0
	}
	if code, handled := runContext(args, &g, out, errOut); handled {
		return code
	}
	j.apply = mode == "apply"
	if !validNativeBaseURL(g.baseURL) || g.token == "" || g.tenant != "" {
		return finish(roomFail("请用租户身份登录社区统一入口，禁止指定 tenant"))
	}
	if j.apply {
		v := os.Getenv("TPCTL_READ_ONLY")
		if !confirm || (v != "" && v != "0" && v != "false") {
			return finish(&apiError{Code: "approval_required", ExitCode: exitDenied, Message: "检查计划后传 --confirm，且须允许写入"})
		}
	}
	if os.Getenv("TPCTL_AUX_BASE_URL") != strings.TrimRight(g.baseURL, "/") || os.Getenv("TPCTL_THINGSVIS_TOKEN") == "" {
		return finish(roomFail("请为同一入口配置 TPCTL_AUX_BASE_URL 和 TPCTL_THINGSVIS_TOKEN"))
	}
	j.c = newClient(g.baseURL, g.token, "", g.timeout)
	if j.apply {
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
		st.Digest = digest
		if e = j.save(); e != nil {
			return e
		}
	} else if err != nil || json.Unmarshal(raw, st) != nil || st.Digest != digest {
		*st = roomState{}
		return roomFail("未找到相符状态或项目、入口、租户已变更，禁止覆盖")
	}
	for _, id := range []string{st.Model, st.Template, st.Device, st.Alarm, st.Dashboard} {
		if id != "" && !roomID.MatchString(id) {
			return roomFail("无效资源 ID")
		}
	}
	if (st.Model == "" && st.Revision != 0) || (st.Template != "" && st.Revision != 1) || (st.Device != "" && st.Template == "") || (st.Alarm != "" && st.Device == "") || (st.Dashboard != "" && st.Alarm == "") {
		return roomFail("状态文件不完整，请从可信备份恢复")
	}
	if st.Pending != "" {
		return roomFail("上次大屏创建结果未知，先核查大屏，禁止重复创建")
	}
	if !j.apply && (st.Model == "" || st.Revision == 0 || st.Template == "" || st.Device == "" || st.Alarm == "" || st.Dashboard == "") {
		return roomFail("项目尚未完成，请核查后用原文件继续 apply")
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
	alarm, ae := roomAlarmEnsure(&core, s.Name+" 高温", st.Device, s.Threshold, j.key("alarm"), st.Alarm)
	if st.Alarm == "" && alarm != "" {
		st.Alarm = alarm
		if e = j.commit("alarm"); e != nil {
			return e
		}
	}
	if ae != nil {
		return ae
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
	j.stage = "verified"
	return nil
}
