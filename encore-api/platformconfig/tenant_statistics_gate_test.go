package platformconfig

import (
	"strings"
	"testing"
)

func TestTenantStatisticsGate(t *testing.T) {
	for _, c := range []struct {
		role            string
		delegated, want bool
	}{
		{"SYS_ADMIN", false, true}, {"SYS_ADMIN", true, false}, {"TENANT_ADMIN", false, false}, {"TENANT_USER", false, false}, {"", false, false},
	} {
		if directStatisticsAdmin([]string{c.role}, c.delegated) != c.want {
			t.Fatal(c.role, c.delegated)
		}
	}
	if directStatisticsAdmin(nil, false) {
		t.Fatal("missing role")
	}
	for _, v := range []string{"", "true", "0", "1"} {
		t.Setenv("TP_TENANT_STATISTICS_VIEW", v)
		q := tenantStatisticsQuery()
		if v == "1" {
			if q != "SELECT payload FROM public.tp_tenant_statistics_v1" {
				t.Fatal("unexpected projection")
			}
		} else if !strings.HasPrefix(q, "WITH tenants AS (") {
			t.Fatal("default query changed")
		}
	}
}
