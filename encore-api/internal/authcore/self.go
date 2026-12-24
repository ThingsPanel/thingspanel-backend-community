package authcore

import (
	"context"
	"net/http"
)

// CheckSelf requires the account's own native session, never a delegated identity.
func (s *Service) CheckSelf(r *http.Request) (User, error) {
	raw, err := Bearer(r)
	if err != nil || raw == "" || len(r.Header.Values("X-Api-Key")) != 0 || len(r.Header.Values("Authorization")) > 1 || len(r.Header.Values("X-Token")) > 1 {
		return User{}, ErrUnauthorized
	}
	u, err := s.Check(r.Context(), raw)
	if err != nil {
		return User{}, err
	}
	if u.Delegated || u.ActorID != "" {
		return User{}, ErrForbidden
	}
	return u, nil
}

// As in CasbinRBAC, an unregistered self-service URL needs no extra grant.
// Registered URLs require an allow rule on a reachable subject and object.
func (a *SQLAccounts) allowSelf(ctx context.Context, u User, path string) error {
	var allowed bool
	err := a.dx().QueryRowContext(ctx, `WITH RECURSIVE
 subjects(id,depth) AS (SELECT CONCAT(id,''),0 FROM users WHERE id=$1 UNION SELECT CONCAT(c.v1,''),s.depth+1 FROM subjects s JOIN casbin_rule c ON c.ptype='g' AND c.v0=s.id WHERE s.depth<10),
 objects(id,depth) AS (SELECT CONCAT(v0,''),0 FROM casbin_rule WHERE ptype='g2' AND v0=$2 UNION SELECT CONCAT(c.v1,''),o.depth+1 FROM objects o JOIN casbin_rule c ON c.ptype='g2' AND c.v0=o.id WHERE o.depth<10)
 SELECT NOT EXISTS(SELECT 1 FROM objects) OR EXISTS(SELECT 1 FROM casbin_rule p JOIN subjects s ON s.id=p.v0 JOIN objects o ON o.id=p.v1 WHERE p.ptype='p' AND p.v2='allow')`, u.ID, path).Scan(&allowed)
	if err != nil {
		return ErrUnavailable
	}
	if !allowed {
		return ErrForbidden
	}
	return nil
}
