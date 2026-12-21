package notification

import (
	"encoding/json"
	"encore.app/l3-core/notification/contract"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

//encore:api public raw method=POST path=/api/v2/notification-groups/preview
func (s *Service) GroupPreviewV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

const activatePath = "/api/v2/notification-groups/activate"
const testBindingsPath = "/api/v2/notification-groups/test"

//encore:api public raw method=POST path=/api/v2/notification-groups/activate
func (s *Service) ActivateBindingsV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=POST path=/api/v2/notification-groups/test
func (s *Service) TestBindingsV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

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

type ruleActivation struct {
	Name    string         `json:"name"`
	Shared  *bool          `json:"shared"`
	Preview previewRequest `json:"preview"`
}
type bindingTest struct {
	ExpiresAt     string           `json:"expiresAt"`
	Targets       []string         `json:"targets"`
	GroupVersions map[string]int64 `json:"groupVersions"`
	Preview       previewRequest   `json:"preview"`
}

func previewTargets(deliveries []contract.SubmitDelivery) []string {
	targets := make([]string, 0, len(deliveries))
	for _, d := range deliveries {
		address := d.Recipient.Address
		masked := maskRecipient(address)
		if name, domain, ok := strings.Cut(address, "@"); ok && name != "" && d.Recipient.Kind == "email" {
			masked = string([]rune(name)[0]) + "***@" + domain
		}
		targets = append(targets, masked)
	}
	return targets
}

func (h *NotificationHTTPHandler) handleBindings(w http.ResponseWriter, r *http.Request, p UserPrincipal, path string) {
	setGroupHTTPHeaders(w)
	if err := requireNotificationScope(p, "notification:manage"); err != nil {
		writeGroupStoreError(w, err)
		return
	}
	if !containsRole(p.Roles, "TENANT_ADMIN") {
		writeGroupDomainError(w, 403, "forbidden", nil)
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if path == testBindingsPath {
		if err := requireNotificationScope(p, "notification:send_test"); err != nil {
			writeGroupStoreError(w, err)
			return
		}
	}
	if (path == activatePath || path == testBindingsPath) && (r.URL.RawQuery != "" || len(r.Header.Values("Idempotency-Key")) != 1 || !validIdempotencyKey(key)) {
		writeGroupDomainError(w, 400, "invalid_request", nil)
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
	var activation ruleActivation
	var test bindingTest
	var err error
	switch path {
	case activatePath:
		_, _, err = readManagementBody(r, "RuleActivation", &activation)
		if err != nil || activation.Shared == nil || strings.TrimSpace(activation.Name) == "" || len([]rune(activation.Name)) > 256 {
			writeGroupDomainError(w, 400, "invalid_request", nil)
			return
		}
		in = activation.Preview
	case testBindingsPath:
		_, _, err = readManagementBody(r, "BindingTest", &test)
		at, e := time.Parse(time.RFC3339Nano, test.ExpiresAt)
		if err != nil || e != nil || at.After(h.Core.now().Add(15*time.Minute)) {
			writeGroupDomainError(w, 400, "invalid_request", nil)
			return
		}
		in = test.Preview
	default:
		raw, e := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
		if e != nil || contract.DecodeStrictJSON(raw, &in) != nil {
			writeGroupDomainError(w, 400, "invalid_request", nil)
			return
		}
	}
	if in.Bindings == nil || len(in.Bindings) > 500 || in.Event.SourceType != "alarm" && in.Event.SourceType != "direct" || !supportsBindings(in.Bindings, true) {
		writeGroupDomainError(w, 400, "invalid_request", nil)
		return
	}
	report := newBindingReport()
	for _, f := range validateGroupBindings(r.Context(), h.Store, p.TenantID, "preview", true, in.Bindings) {
		report.Errors = append(report.Errors, bindingIssue{Reason: f.Reason, Field: f.Field})
	}
	if len(report.Errors) > 0 {
		if path == activatePath || path == testBindingsPath {
			writeGroupDomainError(w, 422, "invalid_group", nil)
			return
		}
		writeGroupSuccess(w, 200, report)
		return
	}
	event := contract.SourceEventV1{TenantID: p.TenantID, Payload: contract.SourceEventPayload{Subject: in.Event.Subject, Text: in.Event.Text, Variables: in.Event.Variables}}
	plan, err := planner.planBindings(r.Context(), p.TenantID, event, contract.GroupView{Bindings: in.Bindings}, in.Event.SourceType, report)
	if err != nil {
		writeGroupDomainError(w, 503, "notification_unavailable", nil)
		return
	}
	if path == activatePath || path == testBindingsPath {
		if plan.BlockedReason != "" || len(plan.Deliveries) == 0 || len(report.Errors) > 0 {
			writeGroupDomainError(w, 422, "invalid_targets", nil)
			return
		}
		if path == testBindingsPath {
			if !slices.Equal(test.Targets, previewTargets(plan.Deliveries)) || !maps.Equal(test.GroupVersions, report.GroupVersions) {
				writeGroupDomainError(w, 409, "preview_changed", nil)
				return
			}
			accepted, e := h.Core.acceptUserIntent(r.Context(), p.TenantID, key, contract.NotificationSubmit{
				Source: contract.SourceRef{Type: "test", ID: "rule-preview"}, ExpiresAt: test.ExpiresAt, Deliveries: plan.Deliveries,
			})
			if e != nil {
				writeGroupStoreError(w, e)
				return
			}
			writeGroupSuccess(w, http.StatusAccepted, accepted)
			return
		}
		group := contract.GroupCreate{Name: activation.Name, Enabled: true, Bindings: in.Bindings}
		digest, e := NotificationIntentDigest(struct {
			Group   contract.GroupCreate
			Purpose string
			Shared  bool
		}{group, in.Event.SourceType, *activation.Shared})
		if e != nil {
			writeGroupDomainError(w, 400, "invalid_request", nil)
			return
		}
		view, e := h.Store.createGroup(r.Context(), p.TenantID, key, digest, group, in.Event.SourceType, !*activation.Shared)
		if e != nil {
			writeGroupStoreError(w, e)
			return
		}
		writeGroupSuccess(w, 200, view)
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
		report.Targets = previewTargets(plan.Deliveries)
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
