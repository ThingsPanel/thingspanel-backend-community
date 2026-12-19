package notification

import (
	"context"
	"encore.app/l3-core/notification/contract"
	"net/http"
	"strings"
)

type bindingCapability struct{}

func bindingV2(r *http.Request) bool { return r.Header.Get("X-Notification-Binding-Version") == "2" }
func bindingContext(r *http.Request) context.Context {
	return context.WithValue(r.Context(), bindingCapability{}, bindingV2(r))
}
func supportsBindings(bs []contract.GroupBinding, v2 bool) bool {
	for _, b := range bs {
		var a recipientBinding
		var c contentBinding
		if contract.DecodeStrictJSON(b.RecipientSource, &a) != nil || contract.DecodeStrictJSON(b.ContentBinding, &c) != nil {
			return false
		}
		if a.Kind != "literal" && a.Kind != "member" && !(v2 && a.Kind == "recipientGroup") {
			return false
		}
		if c.Kind != "text" && c.Kind != "template" && !(v2 && c.Kind == "templateVersion") {
			return false
		}
		if !validReferenceShapes(a, c) {
			return false
		}
	}
	return true
}
func validReferenceShapes(a recipientBinding, c contentBinding) bool {
	if a.Kind == "recipientGroup" {
		if strings.TrimSpace(a.GroupID) == "" || len(a.GroupID) > 256 || a.Recipient != nil || a.UserID != nil || a.ContactField != nil {
			return false
		}
	} else if a.GroupID != "" {
		return false
	}
	if c.Kind == "templateVersion" {
		return strings.TrimSpace(c.VersionID) != "" && len(c.VersionID) <= 256 && c.Title == nil && c.Text == nil && c.TemplateID == nil && c.Locale == nil && c.ParamsMapping == nil
	}
	return c.VersionID == ""
}
func protectGroupRead(r *http.Request, v *contract.GroupView) {
	if !supportsBindings(v.Bindings, bindingV2(r)) {
		v.Bindings = []contract.GroupBinding{}
		v.MigrationState = "binding_upgrade_required"
	}
}
