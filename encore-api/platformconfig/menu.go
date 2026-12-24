package platformconfig

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

type menuNode struct {
	ID           string      `json:"id"`
	ParentID     string      `json:"parent_id"`
	ElementCode  string      `json:"element_code"`
	ElementType  *int16      `json:"element_type"`
	Orders       *int16      `json:"orders"`
	Param1       *string     `json:"param1"`
	Param2       *string     `json:"param2"`
	Param3       *string     `json:"param3"`
	Authority    string      `json:"authority"`
	Description  *string     `json:"description"`
	Remark       *string     `json:"remark"`
	Multilingual *string     `json:"multilingual"`
	RoutePath    *string     `json:"route_path"`
	Children     []*menuNode `json:"children"`
}

//encore:api auth raw sensitive method=GET path=/api/v1/ui_elements/menu
func (s *Service) Menu(w http.ResponseWriter, r *http.Request) {
	data, ok := s.pageIdentity(w, r, "api/v1/ui_elements/menu")
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	nodes, err := loadMenu(ctx, s.database, data.UserID, data.TenantID, data.Roles, false)
	if err != nil {
		writePlatformJSON(w, http.StatusInternalServerError, map[string]any{"code": 500, "message": "menu unavailable"})
		return
	}
	total := 0
	if data.Roles[0] != "TENANT_USER" {
		total = countMenu(nodes)
	}
	response := map[string]any{"total": total, "list": nodes}
	enabled, configured := os.LookupEnv("TP_NOTIFICATION_CENTER_TENANTS")
	if !configured {
		enabled = "*"
	}
	scope := menuNotificationScope(data.TenantID, data.Roles, enabled)
	if scope != "" {
		response["notificationCenter"] = scope
	}
	writePlatformJSON(w, http.StatusOK, map[string]any{"code": 200, "message": "ok", "data": response})
}

func countMenu(nodes []*menuNode) int {
	n := 0
	for _, node := range nodes {
		if !strings.HasPrefix(node.ElementCode, "home_dashboard_") {
			n += 1 + countMenu(node.Children)
		}
	}
	return n
}

func loadMenu(ctx context.Context, db *sql.DB, userID, tenantID string, roles []string, directory bool) ([]*menuNode, error) {
	const fields = `SELECT id,parent_id,element_code,element_type,orders,param1,param2,param3,authority,description,remark,multilingual,route_path FROM sys_ui_elements e `
	role := roles[0]
	admin := role == "SYS_ADMIN" || role == "TENANT_ADMIN"
	q, arg := fields+`WHERE authority::jsonb ? $1 ORDER BY orders`, role
	if directory && role == "SYS_ADMIN" {
		q = fields + `ORDER BY orders`
	} else if !admin {
		q, arg = fields+`WHERE EXISTS(SELECT FROM casbin_rule g JOIN casbin_rule p ON p.v0=g.v1 WHERE g.ptype='g' AND g.v0=$1 AND p.ptype='p' AND p.v1=e.id) ORDER BY orders DESC`, userID
	}
	args := []any{arg}
	if directory && role == "SYS_ADMIN" {
		args = nil
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	children := map[string][]*menuNode{}
	var home *menuNode
	for rows.Next() {
		n := &menuNode{Children: []*menuNode{}}
		if err = scanMenu(rows, n); err != nil {
			return nil, err
		}
		if n.ID == "0" {
			continue
		}
		if n.ElementCode == "home" {
			home = n
		}
		children[n.ParentID] = append(children[n.ParentID], n)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, group := range children {
		for _, n := range group {
			if sub := children[n.ID]; len(sub) > 0 {
				n.Children = sub
			}
		}
	}
	if admin && tenantID != "" && home != nil {
		if err = appendDashboards(ctx, db, tenantID, home); err != nil {
			return nil, err
		}
	}
	return children["0"], nil
}

func appendDashboards(ctx context.Context, db *sql.DB, tenant string, home *menuNode) error {
	rows, err := db.QueryContext(ctx, `SELECT id,dashboard_id,menu_name,sort FROM tenant_dashboard_menus WHERE tenant_id=$1 AND parent_code='home' AND enabled ORDER BY sort,created_at`, tenant)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, dashboard, name string
		var order int16
		if err = rows.Scan(&id, &dashboard, &name, &order); err != nil {
			return err
		}
		kind := int16(3)
		path, icon, hidden := "/home/dashboard/"+dashboard, "mdi:view-dashboard-outline", "0"
		route, remark := "view.visualization_thingsvis-menu-dashboard", "thingsvis-dashboard:"+dashboard
		code := "home_dashboard_" + strings.NewReplacer("-", "_", " ", "_", "/", "_").Replace(dashboard)
		home.Children = append(home.Children, &menuNode{ID: id, ParentID: home.ID, ElementCode: code, ElementType: &kind, Orders: &order, Param1: &path, Param2: &icon, Param3: &hidden, Authority: `["SYS_ADMIN","TENANT_ADMIN"]`, Description: &name, Remark: &remark, RoutePath: &route, Children: []*menuNode{}})
	}
	order := func(n *menuNode) int16 {
		if n.Orders == nil {
			return 0
		}
		return *n.Orders
	}
	sort.SliceStable(home.Children, func(i, j int) bool { return order(home.Children[i]) < order(home.Children[j]) })
	return rows.Err()
}

func scanMenu(rows *sql.Rows, n *menuNode) error {
	return rows.Scan(&n.ID, &n.ParentID, &n.ElementCode, &n.ElementType, &n.Orders, &n.Param1, &n.Param2, &n.Param3, &n.Authority, &n.Description, &n.Remark, &n.Multilingual, &n.RoutePath)
}
func hasRole(roles []string, role string) bool {
	for _, r := range roles {
		if strings.EqualFold(r, role) {
			return true
		}
	}
	return false
}
func menuNotificationScope(tenant string, roles []string, enabled string) string {

	for _, t := range strings.Split(enabled, ",") {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if hasRole(roles, "SYS_ADMIN") && tenant == "" {
			return "platform"
		}
		if t != "*" && t != tenant {
			continue
		}
		if hasRole(roles, "TENANT_ADMIN") {
			return "tenant"
		}
		if hasRole(roles, "SYS_ADMIN") {
			return "platform"
		}
	}
	return ""
}
func writePlatformJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
