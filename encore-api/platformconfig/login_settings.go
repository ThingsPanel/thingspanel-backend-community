package platformconfig

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"encore.app/platformconfig/legacyresponse"
)

//encore:api public raw method=GET path=/api/v1/logo
func (s *Service) Logos(w http.ResponseWriter, r *http.Request) {
	s.loginSettings(w, r, true)
}

//encore:api public raw method=GET path=/api/v1/sys_function
func (s *Service) Functions(w http.ResponseWriter, r *http.Request) {
	s.loginSettings(w, r, false)
}

func (s *Service) loginSettings(w http.ResponseWriter, r *http.Request, logos bool) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if s == nil || s.login == nil || s.labels == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 100001, "message": "settings unavailable"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	lang := r.Header.Get("Accept-Language")
	var data any
	var err error
	if logos {
		rows, e := s.login.Logos(ctx)
		err = e
		data = map[string]any{"total": len(rows), "list": rows}
	} else {
		rows, e := s.login.Functions(ctx)
		if e == nil && r.URL.Query().Get("display") == "authentication" {
			e = s.login.AttachDisplay(ctx, rows)
		}
		err = e
		for i := range rows {
			if key := rows[i].Description; key != nil {
				if translations, ok := s.labels[*key]; ok {
					text := legacyresponse.SelectMessage(translations, lang)
					rows[i].Description = &text
				}
			}
		}
		data = rows
	}
	code := 200
	if err != nil {
		code = 101001
		data = nil
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": s.messages.Message(code, lang), "data": data})
}
