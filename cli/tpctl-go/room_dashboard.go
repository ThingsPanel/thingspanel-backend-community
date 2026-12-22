package main

import (
	_ "embed"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
)

// The public modbus-room-monitor 1.0.0 layout without device identifiers.
//
//go:embed room_dashboard.json
var roomLayout []byte

const roomTemplates = "/api/v1/device/dashboard-templates"
const roomVis = "/thingsvis-api"

var roomID = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")

func roomBoardError(message string) *apiError {
	return &apiError{Code: "failed_precondition", Message: message, ExitCode: exitInvalid}
}

func roomBoardClients(c *client) (client, client, *apiError) {
	platform := *c
	platform.communityAPI = true
	vis := *c
	if err := secondaryToken(&vis, "dashboard-template.instantiate"); err != nil {
		return platform, vis, roomBoardError(err.Error())
	}
	vis.communityAPI = false
	vis.token, vis.tenant = "", ""
	return platform, vis, nil
}

func roomBoardRequest(c *client, method, path string, q url.Values, body, out any) *apiError {
	r, e := c.call(method, path, q, body, "", newRequestID())
	if e != nil {
		return e
	}
	raw := r.body
	if c.communityAPI {
		if e := communityVerdict(raw); e != nil {
			return e
		}
		var wrapper struct{ Data json.RawMessage }
		if json.Unmarshal(raw, &wrapper) != nil {
			return invalidResponse(method, r.status)
		}
		raw = wrapper.Data
	}
	if json.Unmarshal(raw, out) != nil {
		return invalidResponse(method, r.status)
	}
	return nil
}

func roomDashboardCreate(c *client, templateID, deviceID, name string) (string, *apiError) {
	platform, vis, e := roomBoardClients(c)
	if e != nil {
		return "", e
	}
	if !roomID.MatchString(deviceID) || name == "" {
		return "", roomBoardError("请提供有效的设备 ID 和大屏名称")
	}
	auto := templateID == "" || templateID == "auto"
	if auto {
		var list struct {
			List []struct{ ID, BundleKey, Status string }
		}
		if e := roomBoardRequest(&platform, "GET", roomTemplates, url.Values{"page": {"1"}, "pageSize": {"100"}, "keyword": {"机房"}}, nil, &list); e != nil {
			return "", e
		}
		templateID = ""
		for _, t := range list.List {
			if t.BundleKey == "modbus-room-monitor" && t.Status == "READY" {
				if templateID != "" {
					return "", roomBoardError("存在多个机房模板，请明确指定模板 ID")
				}
				templateID = t.ID
			}
		}
	}
	if templateID != "" {
		if !roomID.MatchString(templateID) {
			return "", roomBoardError("无效的大屏模板 ID")
		}
		path := roomTemplates + "/" + templateID
		var compat struct {
			Bindings []struct {
				BindingKey string
				Devices    []struct{ ID string }
			}
		}
		if e := roomBoardRequest(&platform, "GET", path+"/compatible-devices", nil, nil, &compat); e != nil {
			return "", e
		}
		if len(compat.Bindings) == 1 && compat.Bindings[0].BindingKey != "" {
			for _, dev := range compat.Bindings[0].Devices {
				if dev.ID != deviceID {
					continue
				}
				platform.visBearer = vis.visBearer
				body := map[string]any{"name": name, "deviceBindings": []map[string]string{{"bindingKey": compat.Bindings[0].BindingKey, "localDeviceId": deviceID}}}
				var result struct{ DashboardID string }
				if e := roomBoardRequest(&platform, "POST", path+"/instances", nil, body, &result); e != nil {
					return "", e
				}
				if !roomID.MatchString(result.DashboardID) {
					return "", invalidResponse("POST", 200)
				}
				return result.DashboardID, nil
			}
		}
		if !auto {
			return "", roomBoardError("指定大屏模板无法单独绑定该设备")
		}
	}
	return roomEmbeddedDashboard(&vis, deviceID, name)
}

func roomEmbeddedDashboard(vis *client, deviceID, name string) (string, *apiError) {
	const projects = roomVis + "/projects"
	const boards = roomVis + "/dashboards"
	const projectName = "市场看板"
	var result struct{ Data []struct{ ID, Name string } }
	if e := roomBoardRequest(vis, "GET", projects, url.Values{"page": {"1"}, "limit": {"100"}}, nil, &result); e != nil {
		return "", e
	}
	var project, board struct{ ID string }
	for _, p := range result.Data {
		if p.Name == projectName {
			if project.ID != "" {
				return "", roomBoardError("市场看板项目重名，无法确定大屏归属")
			}
			project.ID = p.ID
		}
	}
	if project.ID == "" {
		if len(result.Data) >= 100 {
			return "", roomBoardError("首批项目中找不到市场看板，请先检查项目归属")
		}
		if e := roomBoardRequest(vis, "POST", projects, nil, map[string]string{"name": projectName}, &project); e != nil {
			return "", e
		}
		if !roomID.MatchString(project.ID) {
			return "", invalidResponse("POST", 200)
		}
	}
	var layout map[string]any
	if json.Unmarshal(roomLayout, &layout) != nil {
		return "", roomBoardError("内嵌大屏模板不可用")
	}
	layout["name"] = name
	layout["dataSources"].([]any)[0].(map[string]any)["config"].(map[string]any)["deviceId"] = deviceID
	for _, item := range layout["nodes"].([]any) {
		n := item.(map[string]any)
		if n["type"] == "chart/realtime-history-curve" {
			n["props"].(map[string]any)["config"].(map[string]any)["data"].(map[string]any)["deviceId"] = deviceID
		}
	}
	create := map[string]any{"name": name, "projectId": project.ID, "canvasConfig": layout["canvasConfig"]}
	if e := roomBoardRequest(vis, "POST", boards, nil, create, &board); e != nil {
		return "", e
	}
	if !roomID.MatchString(board.ID) {
		return "", invalidResponse("POST", 200)
	}
	var saved struct{ ID string }
	if e := roomBoardRequest(vis, "PUT", boards+"/"+board.ID, nil, layout, &saved); e != nil {
		return board.ID, e
	}
	if saved.ID != board.ID {
		return board.ID, invalidResponse("PUT", 200)
	}
	return board.ID, nil
}

func roomDashboardVerify(c *client, dashboardID, deviceID string) *apiError {
	if !roomID.MatchString(dashboardID) || !roomID.MatchString(deviceID) {
		return roomBoardError("无效的大屏或设备 ID")
	}
	_, vis, e := roomBoardClients(c)
	if e != nil {
		return e
	}
	var board struct {
		ID          string
		DataSources []struct {
			ID, Type string
			Config   struct {
				DeviceID        string
				RequestedFields []string
			}
		}
		Nodes []struct {
			Type  string
			Data  []struct{ Expression string }
			Props struct {
				Config struct {
					Data struct {
						DeviceID   string
						MetricKeys []string
					}
				}
			}
		}
	}
	if e := roomBoardRequest(&vis, "GET", roomVis+"/dashboards/"+dashboardID, nil, nil, &board); e != nil {
		return e
	}
	if board.ID != dashboardID || len(board.DataSources) != 1 {
		return roomBoardError("大屏 ID 或数据源数量不匹配")
	}
	source := board.DataSources[0]
	if source.Type != "PLATFORM_FIELD" || source.Config.DeviceID != deviceID {
		return roomBoardError("大屏数据源绑定设备不匹配")
	}
	expressions := map[string]bool{}
	trend := false
	for _, node := range board.Nodes {
		if node.Type == "interaction/value-card" {
			for _, d := range node.Data {
				expressions[d.Expression] = true
			}
		}
		if node.Type == "chart/realtime-history-curve" {
			data := node.Props.Config.Data
			if data.DeviceID != deviceID || !slices.Contains(data.MetricKeys, "temperature") {
				return roomBoardError("温度曲线绑定不匹配")
			}
			trend = true
		}
	}
	for _, field := range []string{"temperature", "humidity", "pressure"} {
		if !slices.Contains(source.Config.RequestedFields, field) || !expressions["{{ ds."+source.ID+".data."+field+" }}"] {
			return roomBoardError("大屏缺少指标绑定 " + field)
		}
	}
	if !trend {
		return roomBoardError("大屏缺少温度趋势")
	}
	return nil
}
