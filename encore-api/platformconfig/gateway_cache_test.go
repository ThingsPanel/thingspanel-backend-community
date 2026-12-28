package platformconfig

import (
	"context"
	"encore.app/platformconfig/store"
	"encore.dev/beta/errs"
	"testing"
)

func TestGatewayCacheRequired(t *testing.T) {
	s := Service{login: &store.LoginStore{}}
	if err := s.ProjectGatewayMemberships(context.Background(), &GatewayProjection{Tenant: "isolated"}); err.(*errs.Error).Code != errs.Unavailable {
		t.Fatalf("missing cache did not fail closed: %v", err)
	}
}
