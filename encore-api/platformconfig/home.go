package platformconfig

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"time"
)

type homeBoard struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Config      *string   `json:"config"`
	TenantID    string    `json:"tenant_id"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	HomeFlag    string    `json:"home_flag"`
	Description *string   `json:"description"`
	Remark      *string   `json:"remark"`
	MenuFlag    *string   `json:"menu_flag"`
	VisType     *string   `json:"vis_type"`
}

//encore:api auth raw sensitive method=GET path=/api/v1/board/home
func (s *Service) HomeBoards(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	data, ok := s.pageIdentity(w, r, "api/v1/board/home")
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	var b homeBoard
	err := s.database.QueryRowContext(ctx, `SELECT id,name,config::text,tenant_id,created_at,updated_at,home_flag,description,remark,menu_flag,vis_type FROM boards WHERE tenant_id=$1 AND home_flag='Y' ORDER BY id LIMIT 1`, data.TenantID).Scan(&b.ID, &b.Name, &b.Config, &b.TenantID, &b.CreatedAt, &b.UpdatedAt, &b.HomeFlag, &b.Description, &b.Remark, &b.MenuFlag, &b.VisType)
	var result *homeBoard
	if err == nil {
		result = &b
	} else if err != sql.ErrNoRows {
		http.Error(w, "board query failed", 500)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "success", "data": result})
}
