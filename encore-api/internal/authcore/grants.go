package authcore

import (
	"encoding/json"
	"errors"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"io"
	"net/http"
	"sort"
	"strings"
)

type grantInput struct {
	Role      string   `json:"role_id"`
	Member    string   `json:"user_id"`
	Roles     []string `json:"roles_ids"`
	Functions []string `json:"functions_ids"`
}

func (s *Service) ManageGrants(w http.ResponseWriter, r *http.Request, members bool) {
	u, err := s.CheckSelf(r)
	if err != nil {
		reply(w, nil, err)
		return
	}
	a, ok := s.Accounts.(*SQLAccounts)
	if !ok || u.Authority != "TENANT_ADMIN" || u.TenantID == "" {
		reply(w, nil, ErrForbidden)
		return
	}
	resource, key, kind := "api/v1/casbin/function", "role_id", "p"
	if members {
		resource, key, kind = "api/v1/casbin/user", "user_id", "g"
	}
	if err = a.allowSelf(r.Context(), u, resource); err != nil {
		reply(w, nil, err)
		return
	}
	var id string
	var ids []string
	switch r.Method {
	case "GET":
		id = r.URL.Query().Get(key)
	case "DELETE":
		if err = a.allowSelf(r.Context(), u, strings.TrimPrefix(r.URL.Path, "/")); err != nil {
			reply(w, nil, err)
			return
		}
		id = strings.TrimPrefix(r.URL.Path, "/"+resource+"/")
	case "PUT", "POST":
		var in grantInput
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid grants", 400)
			return
		}
		id, ids = in.Role, in.Functions
		if members {
			id, ids = in.Member, in.Roles
		}
		if ids == nil || len(ids) > 1000 {
			http.Error(w, "invalid grants", 400)
			return
		}
	default:
		w.WriteHeader(405)
		return
	}
	if id == "" || len(id) > 36 {
		http.Error(w, "invalid subject", 400)
		return
	}
	db, err := a.managementDB()
	if err != nil {
		reply(w, nil, ErrUnavailable)
		return
	}
	var result any
	err = db.WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		if members {
			var row struct{ ID string }
			e := tx.Table("users").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND tenant_id=? AND authority=?", id, u.TenantID, "TENANT_USER").Take(&row).Error
			if errors.Is(e, gorm.ErrRecordNotFound) {
				return ErrForbidden
			}
			if e != nil {
				return e
			}
		} else if _, e := lockRole(tx, u.TenantID, id); e != nil {
			return e
		}
		existing := []string{}
		if e := tx.Table("casbin_rule").Where("ptype=? AND v0=?", kind, id).Order("v1").Pluck("v1", &existing).Error; e != nil {
			return e
		}
		if r.Method == "GET" {
			result = existing
			return nil
		}
		sort.Strings(ids)
		for i, value := range ids {
			if len(value) == 0 || len(value) > 36 || (i > 0 && ids[i-1] == value) {
				return ErrConflict
			}
			if members {
				if _, e := lockRole(tx, u.TenantID, value); e != nil {
					return e
				}
			} else {
				var item struct{ Authority string }
				e := tx.Table("sys_ui_elements").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND element_type IN (1,2,3)", value).Take(&item).Error
				if errors.Is(e, gorm.ErrRecordNotFound) {
					return ErrForbidden
				}
				if e != nil {
					return e
				}
				var roles []string
				if json.Unmarshal([]byte(item.Authority), &roles) != nil || !containsGrant(roles, "TENANT_ADMIN") {
					return ErrForbidden
				}
			}
		}
		if r.Method != "POST" {
			if e := tx.Exec("DELETE FROM casbin_rule WHERE ptype=? AND v0=?", kind, id).Error; e != nil {
				return e
			}
		}
		for _, v := range ids {
			if r.Method == "POST" && containsGrant(existing, v) {
				continue
			}
			var effect string
			if !members {
				effect = "allow"
			}
			if e := tx.Exec("INSERT INTO casbin_rule (ptype,v0,v1,v2) VALUES (?,?,?,?)", kind, id, v, effect).Error; e != nil {
				return e
			}

		}
		return nil
	})
	reply(w, result, err)
}
func containsGrant(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}
