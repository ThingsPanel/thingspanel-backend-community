package authcore

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type menuItem struct {
	ID          string      `json:"id"`
	ParentID    string      `json:"parent_id"`
	ElementCode string      `json:"element_code"`
	ElementType int         `json:"element_type"`
	Description *string     `json:"description"`
	Children    []*menuItem `json:"children" gorm:"-"`
	Authority   string      `json:"-"`
}
type menuEdit struct {
	ID           string    `json:"id"`
	ParentID     string    `json:"parent_id"`
	ElementCode  string    `json:"element_code"`
	ElementType  int       `json:"element_type"`
	Description  *string   `json:"description"`
	Authority    string    `json:"authority"`
	Orders       *int      `json:"orders"`
	Param1       *string   `json:"param1"`
	Param2       *string   `json:"param2"`
	Param3       *string   `json:"param3"`
	Multilingual *string   `json:"multilingual"`
	RoutePath    *string   `json:"route_path"`
	Remark       *string   `json:"remark"`
	CreatedAt    time.Time `json:"-"`
}

func (menuEdit) TableName() string { return "sys_ui_elements" }
func (s *Service) Menus(w http.ResponseWriter, r *http.Request) {
	u, e := s.CheckSelf(r)
	if e != nil {
		reply(w, nil, e)
		return
	}
	a, ok := s.Accounts.(*SQLAccounts)
	if !ok || !(u.Authority == "SYS_ADMIN" || r.Method == "GET" && u.Authority == "TENANT_ADMIN") {
		reply(w, nil, ErrForbidden)
		return
	}
	if e = a.allowSelf(r.Context(), u, strings.TrimPrefix(r.URL.Path, "/")); e != nil {
		reply(w, nil, e)
		return
	}
	if r.Method == "DELETE" {
		if e = a.allowSelf(r.Context(), u, "api/v1/ui_elements"); e != nil {
			reply(w, nil, e)
			return
		}
	}
	db, e := a.managementDB()
	if e != nil {
		reply(w, nil, ErrUnavailable)
		return
	}
	db = db.WithContext(r.Context())
	if r.Method == "GET" {
		var items []*menuItem
		e = db.Table("sys_ui_elements").Where("element_type IN (1,2,3)").Order("orders,id").Find(&items).Error
		if e != nil {
			reply(w, nil, e)
			return
		}
		nodes := map[string]*menuItem{}
		roots := []*menuItem{}
		for _, item := range items {
			var roles []string
			if json.Unmarshal([]byte(item.Authority), &roles) == nil && containsGrant(roles, "TENANT_ADMIN") {
				nodes[item.ID] = item
			}
		}
		for _, item := range items {
			if nodes[item.ID] == nil {
				continue
			}
			if item.ParentID == "0" {
				roots = append(roots, item)
			} else if p := nodes[item.ParentID]; p != nil {
				p.Children = append(p.Children, item)
			}
		}
		reply(w, map[string]any{"list": roots}, nil)
		return
	}
	var m menuEdit
	if r.Method == "DELETE" {
		m.ID = strings.TrimPrefix(r.URL.Path, "/api/v1/ui_elements/")
	} else {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
		var roles []string
		if dec.Decode(&m) != nil || dec.Decode(new(any)) != io.EOF || m.ParentID == "" || len(m.ParentID) > 36 || m.ElementCode == "" || !validText(&m.ElementCode, 100) || m.ElementType < 1 || m.ElementType > 4 || m.Orders != nil && (*m.Orders < 0 || *m.Orders > 10000) || json.Unmarshal([]byte(m.Authority), &roles) != nil || len(roles) == 0 || !validText(m.Description, 36) {
			http.Error(w, "invalid menu", 400)
			return
		}
		for _, v := range roles {
			if v != "SYS_ADMIN" && v != "TENANT_ADMIN" {
				http.Error(w, "invalid authority", 400)
				return
			}
		}
		for _, v := range []*string{m.Param1, m.Param2, m.Param3, m.Remark, m.Multilingual, m.RoutePath} {
			if !validText(v, 255) {
				http.Error(w, "invalid menu field", 400)
				return
			}
		}
		if r.Method == "POST" {
			m.ID = uuid.NewString()
		}
	}
	if m.ID == "" || len(m.ID) > 36 {
		http.Error(w, "invalid id", 400)
		return
	}
	e = db.Transaction(func(tx *gorm.DB) error {
		var all []menuEdit
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "parent_id", "authority").Order("id").Find(&all).Error; err != nil {
			return err
		}
		parents := map[string]string{}
		var old string
		for _, v := range all {
			parents[v.ID] = v.ParentID
			if v.ID == m.ID {
				old = v.Authority
			}
		}
		if r.Method != "POST" && parents[m.ID] == "" {
			return ErrConflict
		}
		if r.Method == "DELETE" {
			for _, p := range parents {
				if p == m.ID {
					return ErrConflict
				}
			}
		} else {
			for p, n := m.ParentID, 0; p != "0"; p, n = parents[p], n+1 {
				if p == m.ID || parents[p] == "" || n >= len(all) {
					return ErrConflict
				}
			}
		}
		if r.Method == "POST" {
			return tx.Create(&m).Error
		}
		if r.Method == "DELETE" || old != m.Authority {
			var count int64
			if err := tx.Table("casbin_rule").Where("(ptype='p' AND v1=?) OR (ptype='g2' AND (v0=? OR v1=?))", m.ID, m.ID, m.ID).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return ErrConflict
			}
		}
		if r.Method == "DELETE" {
			return tx.Delete(&m).Error
		}
		return tx.Model(&m).Updates(&m).Error
	})
	reply(w, nil, e)
}
