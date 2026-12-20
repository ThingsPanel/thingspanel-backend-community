package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/mail"
	"regexp"
	"strings"

	"encore.app/l3-core/notification/contract"
)

type RecipientCatalogRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}
type RecipientCatalogMissing struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Channel string `json:"channel"`
	Reason  string `json:"reason"`
}
type RecipientCatalogGroup struct {
	ID        string                    `json:"id"`
	Name      string                    `json:"name"`
	Version   int64                     `json:"version"`
	Members   []RecipientCatalogRef     `json:"members"`
	Reachable map[string]int            `json:"reachable"`
	Missing   []RecipientCatalogMissing `json:"missing"`
}
type RecipientGroupResolution struct {
	Version int64
	Targets []contract.Recipient `json:"-"`
	Missing []RecipientCatalogMissing
}
type catalogPerson struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Version int64  `json:"version"`
	Name    string `json:"name"`
	Email   string `json:"email"`
	Phone   string `json:"phone"`
	Enabled bool   `json:"enabled"`
}
type catalogPeople map[RecipientCatalogRef]catalogPerson

func (p catalogPerson) masked() catalogPerson {
	if p.Email != "" {
		p.Email = maskRecipient(p.Email)
	}
	if p.Phone != "" {
		p.Phone = maskRecipient(p.Phone)
	}
	return p
}

var catalogPhone = regexp.MustCompile(`^\+?[1-9][0-9]{6,14}$`)

func validCatalogAddress(field, value string) bool {
	if field == "phone" {
		return catalogPhone.MatchString(value)
	}
	_, domain, ok := strings.Cut(value, "@")
	if field != "email" || !ok || len(value) > 254 || !strings.Contains(domain, ".") {
		return false
	}
	a, err := mail.ParseAddress(value)
	return err == nil && a.Address == value
}
func catalogAAD(tenant, id string, version int64) SnapshotAAD {
	return SnapshotAAD{ScopeKind: "tenant", TenantID: tenant, ResourceID: id, Version: version, Purpose: "recipient-contact", Slot: "person"}
}

type catalogQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (s *Store) catalogContacts(ctx context.Context, q catalogQuery, tenant string, ids []string, people catalogPeople) error {
	if ids != nil && len(ids) == 0 {
		return nil
	}
	query := "SELECT id, version, enabled, protected_contact FROM notification_contacts WHERE tenant_id=$1"
	args := []any{tenant}
	if ids != nil {
		raw, _ := json.Marshal(ids)
		query += " AND id IN (SELECT jsonb_array_elements_text($2::jsonb))"
		args = append(args, string(raw))
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var version int64
		var enabled bool
		var data []byte
		if err = rows.Scan(&id, &version, &enabled, &data); err != nil {
			return err
		}
		var sealed ProtectedSnapshot
		if s.protector == nil || json.Unmarshal(data, &sealed) != nil {
			return ErrSnapshotProtectionFailed
		}
		raw, e := s.open(ctx, catalogAAD(tenant, id, version), sealed)
		var p catalogPerson
		if e != nil || json.Unmarshal(raw, &p) != nil || p.ID != id || p.Version != version || p.Enabled != enabled || p.Kind != "contact" {
			return ErrSnapshotProtectionFailed
		}
		people[RecipientCatalogRef{"contact", id}] = p
	}
	return rows.Err()
}
func catalogGroups(ctx context.Context, q catalogQuery, tenant, id string) ([]RecipientCatalogGroup, error) {
	rows, err := q.QueryContext(ctx, "SELECT id,name,version,members FROM notification_recipient_groups WHERE tenant_id=$1 AND ($2='' OR id=$2) ORDER BY name,id", tenant, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := []RecipientCatalogGroup{}
	for rows.Next() {
		var g RecipientCatalogGroup
		var raw []byte
		if err = rows.Scan(&g.ID, &g.Name, &g.Version, &raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &g.Members); err != nil {
			return nil, err
		}
		groups = append(groups, g)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if id != "" && len(groups) == 0 {
		return nil, coreFailure(404, "resource_not_found")
	}
	return groups, nil
}
func catalogExpand(g RecipientCatalogGroup, people catalogPeople, channel string) RecipientGroupResolution {
	result := RecipientGroupResolution{Version: g.Version, Targets: []contract.Recipient{}, Missing: []RecipientCatalogMissing{}}
	seen := map[string]bool{}
	for _, ref := range g.Members {
		p, ok := people[ref]
		field, address := "email", p.Email
		if channel == "sms" || channel == "voice" {
			field, address = "phone", p.Phone
		}
		reason := ""
		switch {
		case !ok:
			reason = "member_unavailable"
		case !p.Enabled:
			reason = "disabled"
		case address == "":
			reason = "missing_address"
		case !validCatalogAddress(field, address):
			reason = "invalid_address"
		}
		if reason != "" {
			result.Missing = append(result.Missing, RecipientCatalogMissing{ref.Kind, ref.ID, p.Name, channel, reason})
			continue
		}
		key := strings.ToLower(address)
		if !seen[key] {
			result.Targets = append(result.Targets, contract.Recipient{Kind: field, Address: address})
			seen[key] = true
		}
	}
	return result
}
func (g *RecipientCatalogGroup) preview(people catalogPeople) {
	g.Reachable = map[string]int{}
	g.Missing = []RecipientCatalogMissing{}
	for _, channel := range []string{"email", "sms"} {
		r := catalogExpand(*g, people, channel)
		g.Reachable[channel] = len(r.Targets)
		g.Missing = append(g.Missing, r.Missing...)
	}
}

// ResolveRecipientGroup reads one consistent local snapshot. Never return a partial send plan.
// Callers freeze Version and Targets on first planning, without re-resolving on retry.
func (s *Store) ResolveRecipientGroup(ctx context.Context, tenant, groupID, channel string, members MemberResolver) (RecipientGroupResolution, error) {
	var zero RecipientGroupResolution
	if channel == "phone" {
		channel = "sms"
	}
	if tenant == "" || groupID == "" || (channel != "email" && channel != "sms" && channel != "voice") {
		return zero, coreFailure(400, "invalid_request")
	}
	db, err := s.database()
	if err != nil {
		return zero, err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	groups, err := catalogGroups(ctx, tx, tenant, groupID)
	if err != nil {
		return zero, err
	}
	g := groups[0]
	people := catalogPeople{}
	ids := []string{}
	for _, ref := range g.Members {
		if ref.Kind == "contact" {
			ids = append(ids, ref.ID)
		}
	}
	if err = s.catalogContacts(ctx, tx, tenant, ids, people); err != nil {
		return zero, err
	}
	if err = tx.Commit(); err != nil {
		return zero, err
	}
	field := "email"
	if channel == "sms" || channel == "voice" {
		field = "phone"
	}
	for _, ref := range g.Members {
		if ref.Kind != "member" {
			continue
		}
		if members == nil {
			return zero, ErrLegacyDirectoryUnavailable
		}
		targets, e := members.ResolveMember(ctx, tenant, ref.ID, field)
		if e != nil && !errors.Is(e, ErrLegacyDirectoryUnavailable) {
			return zero, e
		}
		if e != nil || len(targets) != 1 || targets[0].Kind != field {
			continue
		}
		p := catalogPerson{ID: ref.ID, Kind: "member", Enabled: true}
		if field == "phone" {
			p.Phone = targets[0].Address
		} else {
			p.Email = targets[0].Address
		}
		people[ref] = p
	}
	result := catalogExpand(g, people, channel)
	if len(result.Missing) > 0 {
		result.Targets = nil
	}
	return result, nil
}
