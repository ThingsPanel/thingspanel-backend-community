package notification

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"encore.app/l3-core/notification/contract"
	"github.com/google/uuid"
)

//encore:api public raw method=GET path=/api/v2/notification-recipients
func (s *Service) RecipientDirectoryV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=POST path=/api/v2/notification-contacts
func (s *Service) RecipientContactsV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=PUT path=/api/v2/notification-contacts/:id
func (s *Service) RecipientContactV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=GET,POST path=/api/v2/notification-recipient-groups
func (s *Service) RecipientGroupsV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=GET,PUT path=/api/v2/notification-recipient-groups/:id
func (s *Service) RecipientGroupV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=GET path=/api/v2/notification-recipient-groups/:id/references
func (s *Service) RecipientGroupReferencesV2(w http.ResponseWriter, r *http.Request) {
	s.api.ServeHTTP(w, r)
}

// Reuse the verified session's fixed origin and non-redirecting transport.
// /user is tenant constrained by Gin; verify each row again before use.
func (h *NotificationHTTPHandler) catalogMembers(r *http.Request, tenant string, people catalogPeople) error {
	management, ok := h.Verifier.(*ManagementService)
	if !ok {
		return ErrLegacyDirectoryUnavailable
	}
	var client *http.Client
	var base string
	if directory, ok := management.tenantDirectory.(*LegacyDirectoryReader); ok && directory != nil {
		// Native auth verifies the user in-process. Use only the configured
		// directory origin and transport, never its service credential.
		base, client = directory.base+"/api/v1", directory.client
	} else if session, ok := management.sessions.(*LegacySessionChecker); ok && session != nil {
		base, client = strings.TrimSuffix(session.endpoint, "/notification/session-context"), session.client
	}
	if client == nil {
		return ErrLegacyDirectoryUnavailable
	}
	token, err := normalizeBearer(r.Header.Get("Authorization"))
	if err != nil {
		return err
	}
	for page := 1; page <= 100; page++ {
		req, e := http.NewRequestWithContext(r.Context(), "GET", fmt.Sprintf("%s/user?page=%d&page_size=100", base, page), nil)
		if e != nil {
			return e
		}
		req.Header.Set("x-token", token)
		res, e := client.Do(req)
		if e != nil {
			return ErrLegacyDirectoryUnavailable
		}
		raw, e := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		res.Body.Close()
		var envelope struct {
			Code int
			Data *struct {
				Total int
				List  []struct {
					ID, Name, Email, Status string
					Tenant                  string `json:"tenant_id"`
					Phone                   string `json:"phone_number"`
				}
			}
		}
		if e != nil || res.StatusCode != 200 || json.Unmarshal(raw, &envelope) != nil || envelope.Code != 200 || envelope.Data == nil {
			return ErrLegacyDirectoryUnavailable
		}
		for _, m := range envelope.Data.List {
			if m.Tenant != tenant || !validDirectoryPart(m.ID) {
				return ErrLegacyDirectoryUnavailable
			}
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = "成员 " + m.ID
			}
			people[RecipientCatalogRef{"member", m.ID}] = catalogPerson{Kind: "member", ID: m.ID, Name: name, Enabled: m.Status == "N", Email: strings.TrimSpace(m.Email), Phone: strings.TrimSpace(m.Phone)}
		}
		if page*100 >= envelope.Data.Total {
			return nil
		}
	}
	return ErrLegacyDirectoryUnavailable
}

const catalogRoot = "/api/v2/notification-"

func (h *NotificationHTTPHandler) ServeRecipientCatalog(w http.ResponseWriter, r *http.Request, p UserPrincipal) bool {
	if r == nil || !strings.HasPrefix(r.URL.Path, catalogRoot) {
		return false
	}
	parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, catalogRoot), "/"), "/")
	resource := parts[0]
	if resource != "recipients" && resource != "contacts" && resource != "recipient-groups" {
		return false
	}
	setGroupHTTPHeaders(w)
	scope := "notification:read"
	if r.Method != "GET" {
		scope = "notification:manage"
	}
	if p.UserID == "" {
		writeGroupDomainError(w, 401, "authentication_required", nil)
		return true
	}
	if !containsRole(p.Roles, "TENANT_ADMIN") || requireNotificationScope(p, scope) != nil {
		writeGroupDomainError(w, 403, "forbidden", nil)
		return true
	}
	if h == nil || h.Store == nil || h.Store.db == nil {
		writeGroupDomainError(w, 503, "notification_unavailable", nil)
		return true
	}
	id := ""
	if len(parts) > 1 {
		id = parts[1]
	}
	refs := len(parts) == 3 && parts[2] == "references" && resource == "recipient-groups"
	if len(parts) > 2 && !refs || len(parts) > 1 && !validDirectoryPart(id) || resource == "recipients" && len(parts) != 1 {
		writeGroupDomainError(w, 404, "resource_not_found", nil)
		return true
	}
	var data any
	var err error
	status := 200
	switch {
	case r.Method == "GET" && resource != "contacts":
		data, err = h.readCatalog(r, p.TenantID, resource, id, refs)
	case !refs && resource != "recipients" && ((r.Method == "POST" && id == "") || (r.Method == "PUT" && id != "")):
		if r.Method == "POST" {
			status = 201
		}
		data, err = h.writeCatalog(r, p, resource, id)
	default:
		err = coreFailure(404, "resource_not_found")
	}
	var field catalogBadField
	var failure *CoreFailure
	switch {
	case err == nil:
		writeGroupSuccess(w, status, data)
	case errors.As(err, &field):
		writeGroupDomainError(w, 400, "invalid_request", []contract.FieldError{{Field: string(field), Reason: "invalid_request"}})
	case errors.As(err, &failure):
		writeGroupDomainError(w, failure.Status, failure.Reason, nil)
	default:
		writeGroupDomainError(w, 503, "notification_unavailable", nil)
	}
	return true
}

type catalogBadField string

func (e catalogBadField) Error() string { return "invalid recipient field" }

func (h *NotificationHTTPHandler) readCatalog(r *http.Request, tenant, resource, id string, refs bool) (any, error) {
	ctx := r.Context()
	s := h.Store
	people := catalogPeople{}
	if resource == "recipients" {
		if err := h.catalogMembers(r, tenant, people); err != nil {
			return nil, err
		}
		if err := s.catalogContacts(ctx, s.db, tenant, nil, people); err != nil {
			return nil, err
		}
		items := []catalogPerson{}
		q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
		for _, person := range people {
			masked := person.masked()
			if strings.Contains(strings.ToLower(masked.Name+" "+masked.Email+" "+masked.Phone), q) {
				items = append(items, masked)
			}
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].Name == items[j].Name {
				return items[i].ID < items[j].ID
			}
			return items[i].Name < items[j].Name
		})
		return map[string]any{"items": items, "total": len(items)}, nil
	}
	groups, err := catalogGroups(ctx, s.db, tenant, id)
	if err != nil {
		return nil, err
	}
	if refs {
		return s.recipientPolicyReferences(ctx, tenant, id, r.URL.Query())
	}
	ids := []string{}
	needMembers := false
	for _, g := range groups {
		for _, ref := range g.Members {
			if ref.Kind == "member" {
				needMembers = true
			} else {
				ids = append(ids, ref.ID)
			}
		}
	}
	if needMembers {
		if err = h.catalogMembers(r, tenant, people); err != nil {
			return nil, err
		}
	}
	if err = s.catalogContacts(ctx, s.db, tenant, ids, people); err != nil {
		return nil, err
	}
	for i := range groups {
		groups[i].preview(people)
	}
	if id != "" {
		return groups[0], nil
	}
	return map[string]any{"items": groups, "total": len(groups)}, nil
}

type catalogContactInput struct {
	Name     string  `json:"name"`
	Email    *string `json:"email,omitempty"`
	Phone    *string `json:"phone,omitempty"`
	Enabled  *bool   `json:"enabled"`
	Expected int64   `json:"expectedVersion,omitempty"`
}
type catalogGroupInput struct {
	Name     string                `json:"name"`
	Members  []RecipientCatalogRef `json:"members"`
	Expected int64                 `json:"expectedVersion,omitempty"`
}

func (h *NotificationHTTPHandler) writeCatalog(r *http.Request, p UserPrincipal, resource, id string) (any, error) {
	if r.Body == nil {
		return nil, coreFailure(400, "invalid_request")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return nil, coreFailure(400, "invalid_request")
	}
	key := r.Header.Get("Idempotency-Key")
	op := r.Method + " " + resource + "/" + id
	digest := fmt.Sprintf("%x", sha256.Sum256(append([]byte(op+"\x00"), raw...)))
	if !validManagementRequest(key, digest) {
		return nil, catalogBadField("Idempotency-Key")
	}
	keyHash := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
	ctx := r.Context()
	s := h.Store
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", p.TenantID+":"+p.UserID+":"+keyHash); err != nil {
		return nil, err
	}
	var old string
	var snapshot []byte
	err = tx.QueryRowContext(ctx, "SELECT digest,response FROM notification_recipient_audit WHERE tenant_id=$1 AND actor_id=$2 AND key_hash=$3", p.TenantID, p.UserID, keyHash).Scan(&old, &snapshot)
	if err == nil {
		if old != digest {
			return nil, coreFailure(409, "idempotency_conflict")
		}
		return json.RawMessage(snapshot), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var contact catalogContactInput
	var group catalogGroupInput
	var name string
	var expected int64
	if resource == "contacts" {
		err = contract.DecodeStrictJSON(raw, &contact)
		name, expected = contact.Name, contact.Expected
	} else {
		err = contract.DecodeStrictJSON(raw, &group)
		name, expected = group.Name, group.Expected
	}
	if err != nil {
		return nil, coreFailure(400, "invalid_request")
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsAny(name, "\r\n\x00") {
		return nil, catalogBadField("name")
	}
	if id == "" {
		if expected != 0 {
			return nil, catalogBadField("expectedVersion")
		}
		id = uuid.NewString()
	} else {
		if expected < 1 {
			return nil, catalogBadField("expectedVersion")
		}
		query := "SELECT version FROM notification_contacts WHERE tenant_id=$1 AND id=$2 FOR UPDATE"
		if resource != "contacts" {
			query = "SELECT version FROM notification_recipient_groups WHERE tenant_id=$1 AND id=$2 FOR UPDATE"
		}
		var version int64
		err = tx.QueryRowContext(ctx, query, p.TenantID, id).Scan(&version)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, coreFailure(404, "resource_not_found")
		}
		if err != nil {
			return nil, err
		}
		if expected != version {
			return nil, coreFailure(409, "version_conflict")
		}
	}
	var result any
	if resource == "contacts" {
		result, err = s.saveCatalogContact(ctx, tx, p.TenantID, id, name, contact)
	} else {
		result, err = h.saveCatalogGroup(r, tx, p.TenantID, id, name, group)
	}
	if err != nil {
		return nil, err
	}
	snapshot, err = json.Marshal(result)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO notification_recipient_audit(tenant_id,actor_id,key_hash,digest,operation,resource_id,version,response) VALUES($1,$2,$3,$4,$5,$6,$7,$8)", p.TenantID, p.UserID, keyHash, digest, op, id, expected+1, string(snapshot))
	if err != nil {
		return nil, err
	}
	return result, tx.Commit()
}

func (s *Store) saveCatalogContact(ctx context.Context, tx *sql.Tx, tenant, id, name string, input catalogContactInput) (catalogPerson, error) {
	var p catalogPerson
	if input.Enabled == nil {
		return p, catalogBadField("enabled")
	}
	if input.Expected > 0 {
		people := catalogPeople{}
		if err := s.catalogContacts(ctx, tx, tenant, []string{id}, people); err != nil {
			return p, err
		}
		p = people[RecipientCatalogRef{"contact", id}]
	}
	p.ID = id
	p.Kind = "contact"
	p.Name = name
	p.Enabled = *input.Enabled
	p.Version = input.Expected + 1
	if input.Email != nil {
		p.Email = strings.TrimSpace(*input.Email)
	}
	if input.Phone != nil {
		p.Phone = strings.TrimSpace(*input.Phone)
	}
	if p.Email == "" && p.Phone == "" || p.Email != "" && !validCatalogAddress("email", p.Email) {
		return p, catalogBadField("email")
	}
	if p.Phone != "" && !validCatalogAddress("phone", p.Phone) {
		return p, catalogBadField("phone")
	}
	if s.protector == nil {
		return p, ErrSnapshotProtectorUnavailable
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return p, err
	}
	protected, err := s.seal(ctx, catalogAAD(tenant, id, p.Version), raw)
	if err != nil {
		return p, err
	}
	data, err := json.Marshal(protected)
	if err != nil {
		return p, err
	}
	query := "INSERT INTO notification_contacts(tenant_id,id,version,enabled,protected_contact) VALUES($1,$2,$3,$4,$5)"
	if input.Expected != 0 {
		query = "UPDATE notification_contacts SET version=$3,enabled=$4,protected_contact=$5 WHERE tenant_id=$1 AND id=$2"
	}
	_, err = tx.ExecContext(ctx, query, tenant, id, p.Version, p.Enabled, data)
	return p.masked(), err
}

func (h *NotificationHTTPHandler) saveCatalogGroup(r *http.Request, tx *sql.Tx, tenant, id, name string, input catalogGroupInput) (RecipientCatalogGroup, error) {
	ctx := r.Context()
	g := RecipientCatalogGroup{ID: id, Name: name, Version: input.Expected + 1}
	people := catalogPeople{}
	seen := map[RecipientCatalogRef]bool{}
	ids := []string{}
	needMembers := false
	for _, ref := range input.Members {
		if !validDirectoryPart(ref.ID) || (ref.Kind != "member" && ref.Kind != "contact") {
			return g, catalogBadField("members")
		}
		if seen[ref] {
			continue
		}
		seen[ref] = true
		g.Members = append(g.Members, ref)
		if ref.Kind == "member" {
			needMembers = true
		} else {
			ids = append(ids, ref.ID)
		}
	}
	if len(g.Members) == 0 {
		return g, catalogBadField("members")
	}
	if needMembers {
		if err := h.catalogMembers(r, tenant, people); err != nil {
			return g, err
		}
	}
	if err := h.Store.catalogContacts(ctx, tx, tenant, ids, people); err != nil {
		return g, err
	}
	for _, ref := range g.Members {
		if _, ok := people[ref]; !ok {
			return g, coreFailure(404, "resource_not_found")
		}
	}
	g.preview(people)
	raw, err := json.Marshal(g.Members)
	if err != nil {
		return g, err
	}
	query := "INSERT INTO notification_recipient_groups(tenant_id,id,version,name,members) VALUES($1,$2,$3,$4,$5)"
	if input.Expected != 0 {
		query = "UPDATE notification_recipient_groups SET version=$3,name=$4,members=$5 WHERE tenant_id=$1 AND id=$2"
	}
	_, err = tx.ExecContext(ctx, query, tenant, id, g.Version, name, string(raw))
	return g, err
}
