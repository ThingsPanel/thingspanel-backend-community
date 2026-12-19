package notification

import (
	"encoding/json"
	"encore.app/l3-core/notification/contract"
	"errors"
	"io"
	"net/http"
	"strings"
)

//encore:api public raw method=POST path=/api/v2/notification-groups/preview
func (s *Service) GroupPreviewV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

type bindingIssue struct {
	Reason   string `json:"reason"`
	Field    string `json:"field"`
	MemberID string `json:"memberId,omitempty"`
}
type bindingReport struct {
	Status        string           `json:"status"`
	GroupVersions map[string]int64 `json:"groupVersions"`
	TargetCount   int              `json:"targetCount"`
	Deduplicated  int              `json:"deduplicated"`
	Targets       []string         `json:"targets"`
	Title         string           `json:"title"`
	Text          string           `json:"text"`
	Errors        []bindingIssue   `json:"errors"`
	Unchecked     []string         `json:"unchecked"`
	Queued        int              `json:"queued"`
	field         string
}

func newBindingReport() *bindingReport {
	return &bindingReport{Status: "blocked", GroupVersions: map[string]int64{}, Targets: []string{}, Errors: []bindingIssue{}, Unchecked: []string{"routePublication"}, field: "bindings"}
}
func bindingLookupFailure(err error, reason string, blocked func(string) (SourceAcceptancePlan, error)) (SourceAcceptancePlan, error) {
	var failure *CoreFailure
	if errors.As(err, &failure) && failure.Status == 404 {
		return blocked(reason)
	}
	return SourceAcceptancePlan{}, ErrGroupResolution
}

type previewRequest struct {
	Event struct {
		SourceType string                     `json:"sourceType"`
		Subject    string                     `json:"subject"`
		Text       string                     `json:"text"`
		Variables  map[string]json.RawMessage `json:"variables" strictjson:"dynamic-values"`
	} `json:"event"`
	Bindings []contract.GroupBinding `json:"bindings"`
}

func (h *NotificationHTTPHandler) previewBindings(w http.ResponseWriter, r *http.Request, p UserPrincipal) {
	setGroupHTTPHeaders(w)
	if err := requireNotificationScope(p, "notification:manage"); err != nil {
		writeGroupStoreError(w, err)
		return
	}
	if !containsRole(p.Roles, "TENANT_ADMIN") {
		writeGroupDomainError(w, 403, "forbidden", nil)
		return
	}
	if h.Core == nil || h.Store == nil {
		writeGroupDomainError(w, 503, "notification_unavailable", nil)
		return
	}
	planner, ok := h.Core.Planner.(*SourceResolver)
	if !ok || planner == nil || planner.ValidateTarget == nil {
		writeGroupDomainError(w, 503, "notification_unavailable", nil)
		return
	}
	var in previewRequest
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
	if err != nil || len(raw) > 1<<20 || contract.DecodeStrictJSON(raw, &in) != nil || in.Bindings == nil || in.Event.SourceType != "alarm" && in.Event.SourceType != "direct" || !supportsBindings(in.Bindings, true) {
		writeGroupDomainError(w, 400, "invalid_request", nil)
		return
	}
	report := newBindingReport()
	for _, f := range validateGroupBindings(r.Context(), h.Store, p.TenantID, "preview", true, in.Bindings) {
		report.Errors = append(report.Errors, bindingIssue{Reason: f.Reason, Field: f.Field})
	}
	if len(report.Errors) > 0 {
		writeGroupSuccess(w, 200, report)
		return
	}
	event := contract.SourceEventV1{TenantID: p.TenantID, Payload: contract.SourceEventPayload{Subject: in.Event.Subject, Text: in.Event.Text, Variables: in.Event.Variables}}
	plan, err := planner.planBindings(r.Context(), p.TenantID, event, contract.GroupView{Bindings: in.Bindings}, in.Event.SourceType, report)
	if err != nil {
		writeGroupDomainError(w, 503, "notification_unavailable", nil)
		return
	}
	if reason := plan.BlockedReason; reason != "" {
		if reason == "template_variable_unavailable" {
			reason = "missing_variable"
		}
		if reason == "target_limit_exceeded" || reason == "expanded_intent_limit_exceeded" {
			reason = "plan_limit_exceeded"
		}
		if len(report.Errors) == 0 {
			report.Errors = append(report.Errors, bindingIssue{Reason: reason, Field: report.field})
		}
	} else {
		report.Status = "ready"
		report.TargetCount = len(plan.Deliveries)
		for _, d := range plan.Deliveries {
			address := d.Recipient.Address
			masked := maskRecipient(address)
			if name, domain, ok := strings.Cut(address, "@"); ok && name != "" && d.Recipient.Kind == "email" {
				masked = string([]rune(name)[0]) + "***@" + domain
			}
			report.Targets = append(report.Targets, masked)
		}
		first := plan.Deliveries[0].Content
		if first.Title != nil {
			report.Title = *first.Title
		}
		if first.Text != nil {
			report.Text = *first.Text
		}
	}
	writeGroupSuccess(w, 200, report)
}
