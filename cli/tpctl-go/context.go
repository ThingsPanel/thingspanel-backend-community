package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type savedContext struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}
type contexts struct {
	Current string                  `json:"current"`
	Entries map[string]savedContext `json:"entries"`
}

func readContexts() (contexts, string, error) {
	var cfg contexts
	dir := os.Getenv("TPCTL_CONFIG_DIR")
	if dir == "" {
		root, err := os.UserConfigDir()
		if err != nil {
			return cfg, "", err
		}
		dir = filepath.Join(root, "tpctl")
	}
	path := filepath.Join(dir, "contexts.json")
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg.Entries = make(map[string]savedContext)
		return cfg, path, nil
	}
	if err != nil {
		return cfg, path, err
	}
	if !fi.Mode().IsRegular() || (runtime.GOOS != "windows" && fi.Mode().Perm()&0077 != 0) {
		return cfg, path, os.ErrPermission
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, path, err
	}
	if json.Unmarshal(data, &cfg) != nil || cfg.Entries == nil || (cfg.Current != "" && cfg.Entries[cfg.Current].Token == "") {
		return cfg, path, os.ErrInvalid
	}
	for _, entry := range cfg.Entries {
		if !validNativeBaseURL(entry.URL) || entry.Token == "" {
			return cfg, path, os.ErrInvalid
		}
	}
	return cfg, path, nil
}
func (cfg contexts) save(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".contexts-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(cfg)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

// Never combine a saved bearer token with a command-line or environment URL.
func runContext(args []string, g *globalFlags, stdout, stderr io.Writer) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	cmd := args[0]
	manage := cmd == "login" || cmd == "logout" || cmd == "context"
	probe := cmd == "whoami" || cmd == "doctor"
	override := g.explicitBase || os.Getenv("TPCTL_BASE_URL") != "" || g.token != "" || g.tenant != ""
	if !manage && !probe && override {
		return 0, false
	}
	fail := func(exit int, code, msg string) (int, bool) {
		writeError(stdout, stderr, *g, cmd, "", &apiError{ExitCode: exit, Code: code, Message: msg})
		return exit, true
	}
	var cfg contexts
	var path string
	if manage || !override {
		var err error
		cfg, path, err = readContexts()
		if err != nil {
			return fail(exitError, "config_error", "无法读取 contexts.json，请检查配置内容及文件权限 (0600)")
		}
		if !manage && cfg.Current != "" {
			entry := cfg.Entries[cfg.Current]
			g.baseURL, g.token = entry.URL, entry.Token
			g.gateway = true
		}
	}
	if !manage && !probe {
		return 0, false
	}
	args = args[1:]
	if len(args) > 0 && args[len(args)-1] == "--json" {
		args = args[:len(args)-1]
	}
	out := map[string]any{}
	changed := false
	switch cmd {
	case "context":
		switch {
		case len(args) == 1 && args[0] == "list":
			entries := map[string]string{}
			for name, v := range cfg.Entries {
				entries[name] = v.URL
			}
			out["contexts"] = entries
		case len(args) == 2 && args[0] == "use":
			if _, ok := cfg.Entries[args[1]]; !ok {
				return fail(exitNotFound, "not_found", "环境不存在")
			}
			cfg.Current = args[1]
			changed = true
		default:
			return fail(exitUsage, "usage", "tpctl context list | tpctl context use NAME")
		}
	case "logout":
		name := cfg.Current
		if len(args) > 1 {
			return fail(exitUsage, "usage", "tpctl logout [NAME]")
		}
		if len(args) == 1 {
			name = args[0]
		}
		if _, ok := cfg.Entries[name]; !ok {
			return fail(exitNotFound, "not_found", "环境不存在")
		}
		delete(cfg.Entries, name)
		if cfg.Current == name {
			cfg.Current = ""
		}
		changed = true
		out["removed"] = name
	case "login":
		if len(args) == 0 || !validNativeBaseURL(args[0]) || strings.ContainsAny(args[0], "?#") {
			return fail(exitUsage, "usage", "tpctl login HTTPS_URL [--name NAME] --token-stdin（本机回环可用 HTTP）")
		}
		base := strings.TrimRight(args[0], "/")
		name := "default"
		stdin := false
		for i := 1; i < len(args); i++ {
			switch {
			case args[i] == "--name" && i+1 < len(args):
				i++
				name = args[i]
			case args[i] == "--token-stdin":
				stdin = true
			default:
				return fail(exitUsage, "usage", "tpctl login URL [--name NAME] --token-stdin")
			}
		}
		if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, " \t\r\n") {
			return fail(exitUsage, "usage", "环境名不能为空、含空白或以 - 开头")
		}
		if old, exists := cfg.Entries[name]; exists && old.URL != base {
			return fail(exitConflict, "context_conflict", "同名环境已绑定其他地址，请更换 --name 或先 logout")
		}
		if !stdin {
			return fail(exitUsage, "usage", "请通过 --token-stdin 从标准输入传入令牌")
		}
		if info, err := os.Stdin.Stat(); err != nil || info.Mode()&os.ModeCharDevice != 0 {
			return fail(exitUsage, "usage", "为避免回显令牌，请通过管道或重定向提供 --token-stdin")
		}
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 65537))
		if err != nil || len(b) > 65536 {
			return fail(exitInvalid, "invalid_token", "令牌读取失败或过长")
		}
		g.baseURL, g.token = base, strings.TrimSpace(string(b))
		cfg.Current = name
	default:
		if len(args) != 0 {
			return fail(exitUsage, "usage", "请在命令之前指定全局参数")
		}
	}
	if cmd == "login" || probe {
		if !validNativeBaseURL(g.baseURL) {
			return fail(exitUsage, "usage", "仅允许 HTTPS 或本机回环 HTTP")
		}
		if g.token == "" || strings.ContainsAny(g.token, " \t\r\n") {
			return fail(exitDenied, "unauthenticated", "请使用 tpctl login 登录或提供有效令牌")
		}
		c := newClient(g.baseURL, g.token, "", g.timeout)
		c.communityAPI = true
		resp, e := c.call(http.MethodGet, "/api/v1/user/detail", nil, nil, "", "")
		if e != nil {
			return fail(e.ExitCode, e.Code, "身份检查失败，请核对社区 API 地址和令牌")
		}
		var identity struct {
			Data struct {
				ID        string `json:"id"`
				Tenant    string `json:"tenant_id,omitempty"`
				Authority string `json:"authority,omitempty"`
			} `json:"data"`
		}
		if communityVerdict(resp.body) != nil || json.Unmarshal(resp.body, &identity) != nil || identity.Data.ID == "" {
			return fail(exitDenied, "unauthenticated", "身份检查未返回有效用户，请检查令牌及社区 API 入口")
		}
		out["user"] = identity.Data
		out["url"] = g.baseURL
		if cmd == "doctor" {
			c.communityAPI = false
			r, e := c.call(http.MethodGet, "/api/v2/devices?page=1&pageSize=1", nil, nil, "", "")
			if e != nil {
				return fail(e.ExitCode, e.Code, "身份检查通过，原生设备读取失败，请检查 V2 路由和设备权限")
			}
			var result struct {
				Data struct {
					Items *[]json.RawMessage `json:"items"`
				} `json:"data"`
				Error json.RawMessage `json:"error"`
			}
			if json.Unmarshal(r.body, &result) != nil || result.Data.Items == nil || result.Error != nil {
				return fail(exitError, "invalid_response", "原生设备接口响应异常")
			}
			out["devices"] = "ok"
		}
		if cmd == "login" {
			cfg.Entries[cfg.Current] = savedContext{g.baseURL, g.token}
			changed = true
		}
	}
	if changed {
		if err := cfg.save(path); err != nil {
			return fail(exitError, "config_error", "无法保存 contexts.json")
		}
	}
	if manage || !override {
		out["current"] = cfg.Current
	}
	body, _ := json.Marshal(out)
	writeSuccess(stdout, *g, cmd, "", "", &response{status: 200, body: body})
	return 0, true
}
