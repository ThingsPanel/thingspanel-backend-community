package authcore

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"
)

type profileUpdate struct {
	Name         string             `json:"name"`
	Phone        *string            `json:"phone_number"`
	Prefix       string             `json:"phone_prefix"`
	Organization *string            `json:"organization"`
	Timezone     *string            `json:"timezone"`
	Language     *string            `json:"default_language"`
	Avatar       *string            `json:"avatar_url"`
	Info         json.RawMessage    `json:"additional_info"`
	Address      map[string]*string `json:"address"`
}

var profilePhone = regexp.MustCompile(`^\+?[0-9]+( [0-9]+)?$`)

var addressLimits = map[string]int{
	"country": 50, "province": 50, "city": 50, "district": 50, "street": 100,
	"detailed_address": 200, "postal_code": 10, "address_label": 50,
	"longitude": 20, "latitude": 20, "additional_info": 500,
}

func validText(p *string, max int) bool {
	return p == nil || (!strings.ContainsRune(*p, 0) && utf8.RuneCountInString(*p) <= max)
}

func (p *profileUpdate) normalize() bool {
	if p.Phone != nil {
		phone := strings.TrimSpace(*p.Phone)
		if p.Prefix != "" {
			phone = p.Prefix + " " + *p.Phone
		}
		if phone != "" && !profilePhone.MatchString(phone) {
			return false
		}
		p.Phone = &phone
	}
	if !validText(&p.Name, 255) || !validText(p.Phone, 50) || !validText(p.Organization, 200) || !validText(p.Language, 10) || !validText(p.Timezone, 50) || !validText(p.Avatar, 500) {
		return false
	}
	for key, value := range p.Address {
		limit, ok := addressLimits[key]
		if !ok || !validText(value, limit) {
			return false
		}
	}
	if string(p.Info) == "null" {
		p.Info = nil
	}
	if len(p.Info) > 0 {
		if p.Info[0] == '"' {
			var text string
			if json.Unmarshal(p.Info, &text) != nil {
				return false
			}
			p.Info = json.RawMessage(strings.TrimSpace(text))
		}
		if len(p.Info) == 0 || p.Info[0] != '{' || !json.Valid(p.Info) {
			return false
		}
	}
	return p.Name != "" || p.Phone != nil || p.Organization != nil || p.Timezone != nil || p.Language != nil || p.Avatar != nil || p.Info != nil || len(p.Address) > 0
}

func (s *Service) updateOwnProfile(w http.ResponseWriter, r *http.Request) {
	u, err := s.CheckSelf(r)
	if err != nil {
		reply(w, nil, err)
		return
	}
	var p profileUpdate
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err != nil || media != "application/json" || dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF || !p.normalize() {
		http.Error(w, "invalid profile", http.StatusBadRequest)
		return
	}
	a, ok := s.Accounts.(*SQLAccounts)
	if !ok {
		reply(w, nil, ErrUnavailable)
		return
	}
	reply(w, nil, a.updateProfile(r.Context(), u, p))
}

func (a *SQLAccounts) updateProfile(ctx context.Context, u User, p profileUpdate) error {
	if err := a.allowSelf(ctx, u, "api/v1/board/user/update"); err != nil {
		return err
	}
	// A phone number doubles as a login alias. Share the signup lock.
	var locks []string
	var alias string
	if p.Phone != nil && *p.Phone != "" {
		alias = *p.Phone
		if _, suffix, ok := strings.Cut(alias, " "); ok {
			alias = suffix
		}
		locks = []string{"signup-phone:" + *p.Phone, "profile-alias:" + alias}
	}
	tx, release, err := a.dx().beginLocked(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, locks...)
	if err != nil {
		return ErrUnavailable
	}
	defer release()
	if alias != "" {
		var taken bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id<>$1 AND (email=$2 OR phone_number=$2 OR phone_number=$3 OR split_part(phone_number,' ',2)=$3))`, u.ID, *p.Phone, alias).Scan(&taken); err != nil {
			return ErrUnavailable
		}
		if taken {
			return ErrConflict
		}
	}
	var info *string
	if p.Info != nil {
		v := string(p.Info)
		info = &v
	}
	result, err := tx.ExecContext(ctx, `UPDATE users SET name=COALESCE(NULLIF($1,''),name),
 phone_number=COALESCE($2,phone_number),organization=COALESCE($3,organization),
 timezone=COALESCE($4,timezone),default_language=COALESCE($5,default_language),
 avatar_url=COALESCE($6,avatar_url),additional_info=COALESCE($7,additional_info),updated_at=now()
 WHERE id=$8 AND COALESCE(tenant_id,'')=$9 AND authority=$10 AND auth_version=$11 AND status='N'`,
		p.Name, p.Phone, p.Organization, p.Timezone, p.Language, p.Avatar, info, u.ID, u.TenantID, u.Authority, u.Version)
	if err != nil {
		return ErrUnavailable
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrUnauthorized
	}
	if len(p.Address) > 0 {
		// The account row lock serializes self-service writes, including first address creation.
		var exists bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM user_address WHERE user_id=$1)`, u.ID).Scan(&exists); err != nil {
			return ErrUnavailable
		}
		addr := p.Address
		query := `INSERT INTO user_address(user_id,country,province,city,district,street,detailed_address,postal_code,address_label,longitude,latitude,additional_info)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`
		if exists {
			query = `UPDATE user_address SET country=COALESCE($2,country),province=COALESCE($3,province),
 city=COALESCE($4,city),district=COALESCE($5,district),street=COALESCE($6,street),
 detailed_address=COALESCE($7,detailed_address),postal_code=COALESCE($8,postal_code),
 address_label=COALESCE($9,address_label),longitude=COALESCE($10,longitude),
 latitude=COALESCE($11,latitude),additional_info=COALESCE($12,additional_info),updated_time=now() WHERE user_id=$1`
		}
		if _, err = tx.ExecContext(ctx, query, u.ID, addr["country"], addr["province"], addr["city"], addr["district"], addr["street"], addr["detailed_address"], addr["postal_code"], addr["address_label"], addr["longitude"], addr["latitude"], addr["additional_info"]); err != nil {
			return ErrUnavailable
		}
	}
	if tx.Commit() != nil {
		return ErrUnavailable
	}
	return nil
}
