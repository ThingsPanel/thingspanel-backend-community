package notification

import (
	"context"
	"encoding/json"
	"testing"

	"encore.app/l3-core/notification/contract"
)

func TestSnapshotEventType(t *testing.T) {
	legacy := contract.GroupBinding{ContentBinding: json.RawMessage(`{"kind":"text","text":"{{text}}"}`)}
	vendor := contract.GroupBinding{ContentBinding: json.RawMessage(`{"kind":"template","templateId":"sms1"}`)}
	fixed := func(id string) contract.GroupBinding {
		return contract.GroupBinding{ContentBinding: json.RawMessage(`{"kind":"templateVersion","templateVersionId":"` + id + `"}`)}
	}
	lookup := func(_ context.Context, tenant, id string) (TemplateVersion, error) {
		if tenant != "tenant-a" || id == "other" {
			return TemplateVersion{}, coreFailure(404, "resource_not_found")
		}
		return TemplateVersion{TemplateVersionID: id, TemplateContent: TemplateContent{EventType: id}}, nil
	}
	for _, tc := range []struct {
		name     string
		bindings []contract.GroupBinding
		want     string
		invalid  bool
	}{
		{"legacy", []contract.GroupBinding{legacy, vendor}, "", false},
		{"direct", []contract.GroupBinding{legacy, fixed("direct")}, "direct", false},
		{"alarm", []contract.GroupBinding{fixed("alarm"), fixed("alarm")}, "alarm", false},
		{"mixed", []contract.GroupBinding{fixed("alarm"), fixed("direct")}, "", true},
		{"unknown", []contract.GroupBinding{fixed("unknown")}, "", true},
		{"foreign", []contract.GroupBinding{fixed("other")}, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := snapshotEventType(context.Background(), "tenant-a", tc.bindings, lookup)
			if got != tc.want || (err != nil) != tc.invalid {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}
