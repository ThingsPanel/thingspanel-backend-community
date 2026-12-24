package authcore

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/mail"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type memberInput struct {
	profileUpdate
	ID       string   `json:"id"`
	Email    *string  `json:"email"`
	Remark   *string  `json:"remark"`
	Password *string  `json:"password"`
	Salt     string   `json:"salt"`
	Status   *string  `json:"status"`
	Roles    []string `json:"userRoles"`
}

func (s *Service) Members(w http.ResponseWriter, r *http.Request) {
	u, e := s.CheckSelf(r)
	if e != nil {
		reply(w, nil, e)
		return
	}
	a, ok := s.Accounts.(*SQLAccounts)
	if !ok {
		reply(w, nil, ErrUnavailable)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	if e = a.allowSelf(r.Context(), u, path); e != nil {
		reply(w, nil, e)
		return
	}
	self := path == "api/v1/user/update"
	address := strings.HasPrefix(path, "api/v1/user/address/")
	create := r.Method == "POST"
	var in memberInput
	bad := func() { http.Error(w, "invalid account data", 400) }
	if r.Method == "GET" || r.Method == "DELETE" {
		in.ID = strings.TrimPrefix(path, "api/v1/user/")
		if r.Method == "GET" {
			in.ID = strings.TrimPrefix(in.ID, "by-id/")
			if e = a.allowSelf(r.Context(), u, "api/v1/user/"+in.ID); e != nil {
				reply(w, nil, e)
				return
			}
		}
	} else {
		var dest any = &in
		if address {
			dest = &in.Address
			in.ID = strings.TrimPrefix(path, "api/v1/user/address/")
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		if dec.Decode(dest) != nil || dec.Decode(new(any)) != io.EOF {
			bad()
			return
		}
	}
	if self {
		if in.ID != u.ID {
			reply(w, nil, ErrForbidden)
			return
		}
		in = memberInput{ID: u.ID, Remark: in.Remark, Password: in.Password, Salt: in.Salt, profileUpdate: profileUpdate{Name: in.Name}}
	}
	if !create && (len(in.ID) > 36 || in.ID == "") {
		bad()
		return
	}
	if !self && !(in.ID == u.ID && !create && (address || r.Method == "GET")) && u.Authority != "SYS_ADMIN" && u.Authority != "TENANT_ADMIN" {
		reply(w, nil, ErrForbidden)
		return
	}
	if create && (in.Email == nil || in.Phone == nil || *in.Phone == "" || in.Password == nil) {
		bad()
		return
	}
	if in.Email != nil {
		addr, err := mail.ParseAddress(*in.Email)
		if err != nil || addr.Address != *in.Email || len(*in.Email) > 254 {
			bad()
			return
		}
	}
	if in.Status != nil && *in.Status != "N" && *in.Status != "F" || !validText(in.Remark, 255) || len(in.Roles) > 1000 {
		bad()
		return
	}
	if in.Name != "" || in.Phone != nil || in.Organization != nil || in.Timezone != nil || in.Language != nil || in.Info != nil || in.Address != nil {
		if !in.normalize() {
			bad()
			return
		}
	}
	if in.Password != nil {
		password := *in.Password
		if self {
			if strings.EqualFold(u.Email, "test@test.cn") {
				reply(w, nil, ErrForbidden)
				return
			}
			password, e = s.decodePassword(r.Context(), password, in.Salt)
		}
		if e != nil || !validPassword(password) {
			bad()
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			reply(w, nil, ErrUnavailable)
			return
		}
		h := string(hash)
		in.Password = &h
	}
	db, e := a.managementDB()
	if e != nil {
		reply(w, nil, ErrUnavailable)
		return
	}
	db = db.WithContext(r.Context())
	if r.Method == "GET" {
		detail, err := a.Detail(r.Context(), in.ID)
		var target struct {
			Tenant    string `json:"tenant_id"`
			Authority string `json:"authority"`
		}
		if err != nil || json.Unmarshal(detail, &target) != nil || u.Authority != "SYS_ADMIN" && (target.Tenant != u.TenantID || target.Authority == "SYS_ADMIN") {
			reply(w, nil, ErrForbidden)
			return
		}
		reply(w, detail, nil)
		return
	}
	reply(w, nil, db.Transaction(func(tx *gorm.DB) error { return in.write(tx, u, create, r.Method == "DELETE", self, address) }))
}

func (m *memberInput) write(tx *gorm.DB, u User, create, remove, self, address bool) error {
	tenant, authority := u.TenantID, "TENANT_USER"
	if create {
		m.ID = uuid.NewString()
		if u.Authority == "SYS_ADMIN" {
			tenant = uuid.NewString()
			authority = "TENANT_ADMIN"
		}
	} else {
		var target struct {
			TenantID, Authority, Email, Status string
			AuthVersion                        int64
		}
		e := tx.Table("users").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", m.ID).Take(&target).Error
		if errors.Is(e, gorm.ErrRecordNotFound) {
			return ErrForbidden
		}
		if e != nil {
			return e
		}
		tenant, authority = target.TenantID, target.Authority
		if self || address && m.ID == u.ID {
			if m.ID != u.ID || target.AuthVersion != u.Version {
				return ErrUnauthorized
			}
		} else if m.ID == u.ID || authority == "SYS_ADMIN" || u.Authority != "SYS_ADMIN" && (tenant != u.TenantID || authority != "TENANT_USER") {
			return ErrForbidden
		}
		if remove {
			if e := tx.Exec("DELETE FROM casbin_rule WHERE ptype='g' AND v0=?", m.ID).Error; e != nil {
				return e
			}
			return tx.Exec("DELETE FROM users WHERE id=?", m.ID).Error
		}
		// The edit form posts the current status even for a name-only edit.
		if m.Status != nil && target.Status == *m.Status {
			m.Status = nil
		}
		if m.Email != nil && target.Email == *m.Email {
			m.Email = nil
		}
	}
	if m.Phone != nil && *m.Phone != "" {
		var n int64
		if e := tx.Table("users").Where("id<>? AND phone_number=?", m.ID, *m.Phone).Count(&n).Error; e != nil {
			return e
		}
		if n > 0 {
			return ErrConflict
		}
	}
	now := time.Now().UTC()
	if create {
		if e := tx.Exec("INSERT INTO users(id,email,phone_number,password,authority,tenant_id,status,created_at,updated_at,password_last_updated) VALUES(?,?,?,?,?,?,'N',?,?,?)", m.ID, *m.Email, *m.Phone, *m.Password, authority, tenant, now, now, now).Error; e != nil {
			return e
		}
		if authority == "TENANT_ADMIN" {
			if e := tx.Exec("INSERT INTO boards(id,name,config,tenant_id,created_at,updated_at,home_flag) VALUES(?,'Home',?,?,?,?,'Y')", uuid.NewString(), defaultBoard, tenant, now, now).Error; e != nil {
				return e
			}
		}
	}
	fields := map[string]any{"updated_at": now}
	if m.Name != "" {
		fields["name"] = m.Name
	}
	for k, v := range map[string]*string{"email": m.Email, "phone_number": m.Phone, "password": m.Password, "status": m.Status, "remark": m.Remark, "organization": m.Organization, "timezone": m.Timezone, "default_language": m.Language} {
		if v != nil {
			fields[k] = *v
		}
	}
	if m.Info != nil {
		fields["additional_info"] = string(m.Info)
	}
	if m.Password != nil {
		fields["password_last_updated"] = now
	}
	if !create && (m.Email != nil || m.Password != nil || m.Status != nil) {
		fields["auth_version"] = gorm.Expr("auth_version+1")
	}
	if e := tx.Table("users").Where("id=?", m.ID).Updates(fields).Error; e != nil {
		return e
	}
	if len(m.Address) > 0 {
		var n int64
		if e := tx.Table("user_address").Where("user_id=?", m.ID).Count(&n).Error; e != nil {
			return e
		}
		if n == 0 {
			if e := tx.Exec("INSERT INTO user_address(user_id) VALUES(?)", m.ID).Error; e != nil {
				return e
			}
		}
		values := map[string]any{"updated_time": now}
		for k, v := range m.Address {
			if v != nil {
				values[k] = *v
			}
		}
		if e := tx.Table("user_address").Where("user_id=?", m.ID).Updates(values).Error; e != nil {
			return e
		}
	}
	if m.Roles != nil && authority == "TENANT_USER" {
		sort.Strings(m.Roles)
		if e := tx.Exec("DELETE FROM casbin_rule WHERE ptype='g' AND v0=?", m.ID).Error; e != nil {
			return e
		}
		for i, id := range m.Roles {
			if i > 0 && m.Roles[i-1] == id {
				return ErrConflict
			}
			if _, e := lockRole(tx, tenant, id); e != nil {
				return e
			}
			if e := tx.Exec("INSERT INTO casbin_rule(ptype,v0,v1) VALUES('g',?,?)", m.ID, id).Error; e != nil {
				return e
			}
		}
	} else if len(m.Roles) > 0 {
		return ErrForbidden
	}
	return nil
}
