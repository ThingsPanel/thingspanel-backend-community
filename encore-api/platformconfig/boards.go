package platformconfig

import (
	"context"
	"encoding/json"
	"errors"

	"net/http"

	"strconv"
	"time"

	"encore.app/platformconfig/store"
	"gorm.io/gorm"
)

//encore:api auth raw sensitive method=GET path=/api/v1/board
func (s *Service) Boards(w http.ResponseWriter, r *http.Request) {
	s.boardRequest(w, r, "api/v1/board")
}

func (s *Service) boardRequest(w http.ResponseWriter, r *http.Request, resource string) {
	d, ok := s.pageIdentity(w, r, resource)
	if !ok {
		return
	}
	if d.TenantID == "" {
		http.Error(w, "forbidden", 403)
		return
	}
	if s.login == nil {
		http.Error(w, "unavailable", 503)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("page_size"))
	pageData, err := s.login.Boards(ctx, d.TenantID, q.Get("name"), q.Get("home_flag"), q.Get("vis_type"), page, size)
	var data any = pageData
	code := 200
	if err != nil {
		data = nil
		code = 101001
		if errors.Is(err, gorm.ErrInvalidData) {
			code = 100002
		}
		if errors.Is(err, store.ErrExistingHome) {
			code = 203004
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": s.messages.Message(code, r.Header.Get("Accept-Language")), "data": data})
}
