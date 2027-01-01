package main

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// A local preview deliberately omits IDs, credentials, query values, and bodies.
// Never interpret this result as a server-side permission or conflict check.
func localPreview(in *invocation, body any, stdout, stderr io.Writer) int {
	c, g := in.cmd, in.global
	fail := func(msg string) int {
		writeError(stdout, stderr, g, c.name, "", &apiError{Code: "invalid_input", Message: msg, ExitCode: exitInvalid})
		return exitInvalid
	}
	if c.downloadFile {
		path := in.last("output-file")
		if _, err := os.Lstat(path); path == "" || !os.IsNotExist(err) {
			return fail("需要尚不存在的 --output-file")
		}
	}
	if c.uploadFile {
		st, err := os.Stat(in.last("file"))
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > nativeAssetMaxBytes {
			return fail("图片须为不超过 10 MiB 的非空普通文件")
		}
	}
	result := map[string]any{"dry_run": true, "sent": false, "method": c.method, "path": c.path, "side_effect": c.sideEffect, "requires_confirmation": c.confirm, "legacy": (c.communityAPI && c.business == nil) || c.legacy, "checks": []string{"arguments", "request_construction"}}
	if (g.gateway || macGateway()) && needsCorePrefix(c.path) {
		result["path"] = "/automation-core" + c.path
	}
	for _, e := range discoveryCatalog(commands()) {
		if c.name != e.Name && !(strings.HasPrefix(c.name, "native-") && c.method == e.Method && c.path == e.Path) {
			continue
		}
		for _, set := range readContracts() {
			schema := set.Operations[e.Name].Body
			if schema == nil {
				continue
			}
			obj, ok := body.(map[string]any)
			if !ok {
				return fail("需要 JSON 对象")
			}
			var missing []string
			required, _ := schema["required"].([]any)
			for _, key := range required {
				if _, ok := obj[key.(string)]; !ok {
					missing = append(missing, key.(string))
				}
			}
			if len(missing) > 0 {
				sort.Strings(missing)
				return fail(fmt.Sprintf("缺少必填字段 %s", strings.Join(missing, ", ")))
			}
			result["checks"] = []string{"arguments", "request_construction", "top_level_required_fields"}
		}
		break
	}
	writeJSON(stdout, map[string]any{"ok": true, "command": c.name, "data": result}, g.pretty)
	return exitOK
}
