package system

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"

	"encore.app/platformconfig/legacyresponse"
)

// SystemTime returns Unix seconds for clients synchronizing their clocks.
//
//encore:api public raw method=GET path=/api/v1/systime
func SystemTime(w http.ResponseWriter, r *http.Request) {
	writePublicValue(w, r, "systime", time.Now().Unix())
}

// SystemVersion exposes only the release label, excluding management metadata.
//
//encore:api public raw method=GET path=/api/v1/sys_version
func SystemVersion(w http.ResponseWriter, r *http.Request) {
	version := strings.TrimSpace(os.Getenv("TP_PLATFORM_VERSION"))
	if version == "" {
		version = "dev"
	}
	writePublicValue(w, r, "version", version)
}

func writePublicValue(w http.ResponseWriter, r *http.Request, key string, value any) {
	msg := legacyresponse.SelectMessage(map[string]string{"zh_CN": "操作成功", "en_US": "Success"}, r.Header.Get("Accept-Language"))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": msg, "data": map[string]any{key: value}})
}
