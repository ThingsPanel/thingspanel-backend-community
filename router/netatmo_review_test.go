package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/casbin/casbin/v2"
	"project/internal/servicecredential"
	"project/pkg/endpoint"
	"project/pkg/global"
)

func TestNetatmoNativePermissionAndDisabledRoutes(t *testing.T) {
	t.Setenv(servicecredential.NetatmoReviewEnv, "")
	old := global.CasbinEnforcer
	t.Cleanup(func() { global.CasbinEnforcer = old })
	e, err := casbin.NewEnforcer("../configs/casbin.conf")
	if err != nil {
		t.Fatal(err)
	}
	global.CasbinEnforcer = e
	owner := servicecredential.OwnerPrincipal{UserID: "owner-a", TenantID: "tenant-a", Authority: "TENANT_ADMIN"}
	for _, r := range []string{"api/v1/service/access", "api/v1/device/service/access/batch"} {
		if netatmoNativePermission(owner, r) {
			t.Fatal("unregistered resource accepted")
		}
		f := "fixture-" + r
		if _, err = e.AddNamedGroupingPolicy("g2", r, f); err != nil {
			t.Fatal(err)
		}
		if _, err = e.AddPolicy("role-a", f, "allow"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = e.AddNamedGroupingPolicy("g", "owner-a", "role-a"); err != nil {
		t.Fatal(err)
	}
	if !netatmoNativePermission(owner, "api/v1/service/access") || !netatmoNativePermission(owner, "api/v1/device/service/access/batch") {
		t.Fatal("authorized owner denied")
	}
	other := owner
	other.Delegated = true
	if netatmoNativePermission(other, "api/v1/service/access") {
		t.Fatal("delegated permitted")
	}
	if _, err = e.RemoveNamedGroupingPolicy("g", "owner-a", "role-a"); err != nil {
		t.Fatal(err)
	}
	if netatmoNativePermission(owner, "api/v1/service/access") {
		t.Fatal("removed role accepted")
	}
	routes, err := servicecredential.NewNetatmoReviewRoutes(nil, nil, nil, netatmoNativePermission)
	if err != nil || routes != nil {
		t.Fatal("default flag must be disabled")
	}
	scope := endpoint.NewScope()
	servicecredential.RegisterNetatmoReviewRoutes(scope, routes)
	for _, op := range scope.Operations() {
		w := httptest.NewRecorder()
		scope.HTTPHandler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, op.Path, nil))
		if w.Code != 404 || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal("disabled route admitted", op.Path, w.Code)
		}
	}
	if len(scope.Operations()) != 7 {
		t.Fatal("review operation contract")
	}
	t.Setenv(servicecredential.NetatmoReviewEnv, "true")
	routes, err = servicecredential.NewNetatmoReviewRoutes(nil, nil, nil, netatmoNativePermission)
	if err == nil || routes != nil {
		t.Fatal("incomplete configuration admitted")
	}
}
