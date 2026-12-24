package platformconfig

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"encore.app/l1-access/authn"
	"encore.app/platformconfig/app"
	"encore.app/platformconfig/authorization"
)

type currentPolicy struct{ db *sql.DB }

// Read account and both Casbin hierarchies from one snapshot. Bound inheritance
// to the Community enforcer's default maximum of ten edges.
func (p currentPolicy) check(ctx context.Context, user, tenant, resource string, requireRegistration, adminOnly bool) (string, error) {
	if p.db == nil || user == "" || resource == "" {
		return "", app.ErrUnauthorized
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var role string
	err := p.db.QueryRowContext(ctx, `WITH RECURSIVE
 subjects(id,depth) AS (SELECT $1::text,0 UNION SELECT c.v1::text,s.depth+1 FROM subjects s JOIN casbin_rule c ON c.ptype='g' AND c.v0=s.id WHERE s.depth<10),
 objects(id,depth) AS (SELECT $3::text,0 UNION SELECT c.v1::text,o.depth+1 FROM objects o JOIN casbin_rule c ON c.ptype='g2' AND c.v0=o.id WHERE o.depth<10)
 SELECT authority FROM users WHERE id=$1 AND status='N' AND COALESCE(tenant_id,'')=$2
 AND authority IN ('SYS_ADMIN','TENANT_ADMIN','TENANT_USER') AND ($2<>'' OR authority='SYS_ADMIN')
 AND (NOT $5::boolean OR authority='SYS_ADMIN')
 AND CASE WHEN EXISTS(SELECT FROM objects WHERE depth=1) THEN
 EXISTS(SELECT FROM casbin_rule p JOIN subjects s ON s.id=p.v0 JOIN objects o ON o.id=p.v1 WHERE p.ptype='p' AND p.v2='allow')
 ELSE NOT $4::boolean END`, user, tenant, resource, requireRegistration, adminOnly).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", app.ErrUnauthorized
	}
	if err != nil {
		return "", app.ErrUnavailable
	}
	return role, nil
}

func (p currentPolicy) Authorize(ctx context.Context, principal app.Principal, op app.Operation) error {
	admin := op != app.ReadEnum && op != app.ReadLanguages && op != app.ReadProtocols
	_, err := p.check(ctx, principal.SubjectID, principal.TenantID, authorization.Resource(op), true, admin)
	return err
}

func (s *Service) pageIdentity(w http.ResponseWriter, r *http.Request, resource string) (*authn.Data, bool) {
	w.Header().Set("Cache-Control", "no-store")
	d := authn.CurrentData()
	if d == nil {
		http.Error(w, "unauthorized", 401)
		return nil, false
	}
	if s == nil || s.database == nil {
		http.Error(w, "unavailable", 503)
		return nil, false
	}
	role, err := (currentPolicy{s.database}).check(r.Context(), d.UserID, d.TenantID, resource, false, false)
	if err != nil {
		if errors.Is(err, app.ErrUnauthorized) {
			http.Error(w, "forbidden", 403)
		} else {
			http.Error(w, "unavailable", 503)
		}
		return nil, false
	}
	identity := *d
	identity.Roles = []string{role}
	return &identity, true
}
