package platformconfig

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"encore.app/platformconfig/store"
	"github.com/google/uuid"
)

func (s *Service) configTenant(w http.ResponseWriter, r *http.Request, id string) string {
	paths := []string{"api/v1/device_config", "api/v2/device-configurations"}
	if id != "" {
		paths = []string{"api/v1/device_config/:id", "api/v1/device_config/" + id, "api/v2/device-configurations/:id", "api/v2/device-configurations/" + id}
	}
	var tenant string
	for _, path := range paths {
		d, ok := s.pageIdentity(w, r, path)
		if !ok {
			return ""
		}
		if d.Delegated || d.TenantID == "" || len(d.AuthorizedDeviceIDs) > 0 || len(d.Roles) != 1 || (d.Roles[0] != "TENANT_ADMIN" && d.Roles[0] != "TENANT_USER") {
			http.Error(w, "forbidden", 403)
			return ""
		}
		tenant = d.TenantID
	}
	return tenant
}
func configResult(w http.ResponseWriter, data any, status int, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "resource not found", 404)
		return
	}
	if err != nil {
		http.Error(w, "configuration unavailable", 503)
		return
	}
	writePlatformJSON(w, status, map[string]any{"data": data, "meta": map[string]string{"requestId": uuid.NewString()}})
}
func validConfigText(v string, max int) bool {
	return utf8.ValidString(v) && !strings.ContainsRune(v, 0) && utf8.RuneCountInString(v) <= max
}
func validConfigKind(v string) bool { return v == "1" || v == "2" || v == "3" }

//encore:api auth raw sensitive method=GET path=/api/v2/device-configurations
func (s *Service) ListDeviceConfigurations(w http.ResponseWriter, r *http.Request) {
	tenant := s.configTenant(w, r, "")
	if tenant == "" {
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	limits := map[string]int{"search": 99, "deviceType": 1, "protocolType": 36, "deviceTemplateId": 36, "page": 6, "pageSize": 3}
	for k, v := range q {
		if limits[k] == 0 || len(v) != 1 || !validConfigText(v[0], limits[k]) {
			http.Error(w, "invalid filter", 400)
			return
		}
	}
	f := store.ConfigFilter{Search: q.Get("search"), Kind: q.Get("deviceType"), Protocol: q.Get("protocolType"), Template: q.Get("deviceTemplateId"), Page: 1, Size: 20}
	if q.Has("page") {
		f.Page, _ = strconv.Atoi(q.Get("page"))
	}
	if q.Has("pageSize") {
		f.Size, _ = strconv.Atoi(q.Get("pageSize"))
	}
	if err != nil || f.Page < 1 || f.Size < 1 || f.Size > 200 || (f.Kind != "" && !validConfigKind(f.Kind)) || (f.Template != "" && uuid.Validate(f.Template) != nil) {
		http.Error(w, "invalid configuration query", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	out, err := s.login.RegisteredConfigs(ctx, tenant, f)
	configResult(w, out, 200, err)
}

//encore:api auth raw sensitive method=GET path=/api/v2/device-configurations/:id
func (s *Service) GetDeviceConfiguration(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v2/device-configurations/")
	if len(id) != 36 || uuid.Validate(id) != nil || r.URL.RawQuery != "" {
		http.Error(w, "invalid configuration request", 400)
		return
	}
	tenant := s.configTenant(w, r, id)
	if tenant == "" {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	out, err := s.login.RegisteredConfig(ctx, tenant, id)
	if err == nil {
		w.Header().Set("ETag", out.Version())
	}
	configResult(w, out, 200, err)
}

//encore:api auth raw sensitive method=POST path=/api/v2/device-configurations
func (s *Service) CreateDeviceConfiguration(w http.ResponseWriter, r *http.Request) {
	tenant := s.configTenant(w, r, "")
	if tenant == "" {
		return
	}
	var body struct {
		store.ConfigRegistration
		Protocol   json.RawMessage `json:"protocolConfig"`
		Additional json.RawMessage `json:"additionalInfo"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if r.URL.RawQuery != "" || dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid configuration", 400)
		return
	}
	in := body.ConfigRegistration
	in.Name = strings.TrimSpace(in.Name)
	if in.ProtocolType == "" {
		in.ProtocolType = "MQTT"
	}
	if in.VoucherType == "" {
		in.VoucherType = "ACCESSTOKEN"
	}
	if in.DeviceConnType == "" {
		in.DeviceConnType = "A"
	}
	if in.Name == "" || !validConfigText(in.Name, 99) || !validConfigKind(in.DeviceType) || !validConfigText(in.ProtocolType, 36) || !validConfigText(in.VoucherType, 36) || (in.DeviceConnType != "A" && in.DeviceConnType != "B") || (in.Description != nil && !validConfigText(*in.Description, 255)) || (in.Remark != nil && !validConfigText(*in.Remark, 255)) || (in.DeviceTemplateID != nil && (len(*in.DeviceTemplateID) != 36 || uuid.Validate(*in.DeviceTemplateID) != nil)) {
		http.Error(w, "invalid configuration fields", 400)
		return
	}
	if in.DeviceTemplateID != nil {
		for _, p := range []string{"api/v1/device/template/detail/:id", "api/v1/device/template/detail/" + *in.DeviceTemplateID} {
			if _, ok := s.pageIdentity(w, r, p); !ok {
				return
			}
		}
	}
	value := func(raw json.RawMessage) *string {
		if raw == nil {
			return nil
		}
		s := string(raw)
		return &s
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	out, err := s.login.RegisterConfig(ctx, tenant, in, value(body.Protocol), value(body.Additional))
	if err == nil {
		w.Header().Set("ETag", out.Version())
		w.Header().Set("Location", "/api/v2/device-configurations/"+out.ID)
	}
	configResult(w, out, 201, err)
}
