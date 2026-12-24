package authcore

import (
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type managedRole struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description *string   `json:"description"`
	TenantID    string    `json:"tenant_id"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (managedRole) TableName() string { return "roles" }

func (a *SQLAccounts) managementDB() (*gorm.DB, error) {
	var d gorm.Dialector = postgres.New(postgres.Config{Conn: a.DB})
	if a.Dialect == DialectMySQL {
		d = mysql.New(mysql.Config{Conn: a.DB, SkipInitializeWithVersion: true})
	}
	return gorm.Open(d, &gorm.Config{DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent)})
}
func (s *Service) ManageRoles(w http.ResponseWriter, r *http.Request) {
	u, err := s.CheckSelf(r)
	if err != nil {
		reply(w, nil, err)
		return
	}
	a, ok := s.Accounts.(*SQLAccounts)
	if !ok {
		reply(w, nil, ErrUnavailable)
		return
	}
	if u.Authority != "TENANT_ADMIN" || u.TenantID == "" {
		reply(w, nil, ErrForbidden)
		return
	}
	if err = a.allowSelf(r.Context(), u, "api/v1/role"); err != nil {
		reply(w, nil, err)
		return
	}
	if r.Method == "DELETE" {
		if err = a.allowSelf(r.Context(), u, strings.TrimPrefix(r.URL.Path, "/")); err != nil {
			reply(w, nil, err)
			return
		}
	}
	db, err := a.managementDB()
	if err != nil {
		reply(w, nil, ErrUnavailable)
		return
	}
	db = db.WithContext(r.Context())
	var result any
	invalid := func() { http.Error(w, "invalid role parameters", 400) }
	switch r.Method {
	case "GET":
		q := r.URL.Query()
		page, e := strconv.ParseInt(q.Get("page"), 10, 32)
		size, e2 := strconv.Atoi(q.Get("page_size"))
		name := q.Get("name")
		if e != nil || e2 != nil || page < 1 || size < 1 || size > 1000 || !validText(&name, 255) {
			invalid()
			return
		}
		var total int64
		rows := []managedRole{}
		query := db.Model(&managedRole{}).Where("tenant_id = ?", u.TenantID)
		if name != "" {
			query = query.Where("name LIKE ?", "%"+name+"%")
		}
		if err = query.Count(&total).Error; err == nil {
			err = query.Order("updated_at,id").Offset((int(page) - 1) * size).Limit(size).Find(&rows).Error
		}
		result = map[string]any{"list": rows, "total": total}
	case "POST", "PUT":
		var input struct {
			ID          string
			Name        string
			Description *string
		}
		body := http.MaxBytesReader(w, r.Body, 16384)
		dec := json.NewDecoder(body)
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || strings.TrimSpace(input.Name) == "" || !validText(&input.Name, 255) || !validText(input.Description, 500) {
			invalid()
			return
		}
		if r.Method == "POST" {
			err = db.Create(&managedRole{ID: uuid.NewString(), TenantID: u.TenantID, Name: input.Name, Description: input.Description}).Error
			break
		}
		err = db.Transaction(func(tx *gorm.DB) error {
			role, e := lockRole(tx, u.TenantID, input.ID)
			if e != nil {
				return e
			}
			role.Name = input.Name
			if input.Description != nil {
				role.Description = input.Description
			}
			result = role
			return tx.Model(role).Where("tenant_id = ?", u.TenantID).Select("Name", "Description", "UpdatedAt").Updates(role).Error
		})
	case "DELETE":
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/role/")
		err = db.Transaction(func(tx *gorm.DB) error {
			role, e := lockRole(tx, u.TenantID, id)
			if e != nil {
				return e
			}
			var count int64
			if e = tx.Table("casbin_rule").Where("ptype = ? AND v1 = ?", "g", id).Count(&count).Error; e != nil {
				return e
			}
			if count > 0 {
				return ErrConflict
			}
			if e = tx.Exec("DELETE FROM casbin_rule WHERE ptype = ? AND v0 = ?", "p", id).Error; e != nil {
				return e
			}
			return tx.Where("tenant_id = ?", u.TenantID).Delete(role).Error
		})
	default:
		w.WriteHeader(405)
		return
	}
	reply(w, result, err)
}
func lockRole(tx *gorm.DB, tenant, id string) (*managedRole, error) {
	var role managedRole
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ? AND id = ?", tenant, id).Take(&role).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrForbidden
	}
	return &role, err
}
