package notification

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"encore.app/l3-core/notification/contract"
)

var ErrGroupResolution = errors.New("notification_group_resolution_unavailable")

// MemberResolver must use an authorized tenant-scoped legacy adapter. An
// application user ID is never itself a provider chat/user recipient.
type MemberResolver interface {
	ResolveMember(context.Context, string, string, string) ([]contract.Recipient, error)
}

type policyReader interface {
	PolicyAt(context.Context, string, string, string, time.Time) (policyPublication, error)
}

type SourceResolver struct {
	Groups         GroupResolver
	Policies       policyReader
	Members        MemberResolver
	ValidateTarget func(context.Context, string, contract.SubmitDelivery) error
	Now            func() time.Time
}

type recipientBinding struct {
	GroupID      string              `json:"recipientGroupId,omitempty"`
	Kind         string              `json:"kind"`
	Recipient    *contract.Recipient `json:"recipient,omitempty"`
	UserID       *string             `json:"userId,omitempty"`
	ContactField *string             `json:"contactField,omitempty"`
}

type contentBinding struct {
	VersionID     string             `json:"templateVersionId,omitempty"`
	Kind          string             `json:"kind"`
	Title         *string            `json:"title,omitempty"`
	Text          *string            `json:"text,omitempty"`
	TemplateID    *string            `json:"templateId,omitempty"`
	Locale        *string            `json:"locale,omitempty"`
	ParamsMapping *map[string]string `json:"paramsMapping,omitempty"`
}

// Definite contact errors are recorded per target. Transient lookup errors
// abort planning before any delivery is accepted, so a retry cannot duplicate it.
func (r *SourceResolver) PlanSourceEvent(ctx context.Context, tenant string, event contract.SourceEventV1) (SourceAcceptancePlan, error) {
	plan := SourceAcceptancePlan{Event: event}
	blocked := func(reason string) (SourceAcceptancePlan, error) {
		plan.Deliveries = nil
		plan.BlockedReason = reason
		return plan, nil
	}
	if tenant == "" || event.TenantID != tenant || r.Groups == nil || r.Policies == nil || r.ValidateTarget == nil {
		return plan, ErrGroupResolution
	}
	now := time.Now()
	if r.Now != nil {
		now = r.Now()
	}
	expires, err := time.Parse(time.RFC3339Nano, event.ExpiresAt)
	if err != nil {
		return plan, ErrGroupResolution
	}
	if !expires.After(now) {
		return blocked("blocked_expired")
	}
	occurred, err := time.Parse(time.RFC3339Nano, event.OccurredAt)
	if err != nil || !validPolicySelection(event) {
		return plan, coreFailure(422, "invalid_source_event")
	}
	eventType := "alarm"
	if string(event.Payload.Variables["sourceType"]) == `"automation"` {
		eventType = "direct"
		if event.UseDefault {
			return blocked("event_type_mismatch")
		}
	}
	p, err := r.Policies.PolicyAt(ctx, tenant, event.SourceDeploymentID, event.NotificationGroupID, occurred)
	if err != nil {
		return plan, err
	}
	if event.UseDefault && p.ID == "" {
		return blocked("no_default")
	}
	if !event.UseDefault && p.ID != event.NotificationGroupID {
		return blocked("policy_unavailable")
	}
	if !p.Published || p.Revision < 1 || (event.GroupRevision > 0 && event.GroupRevision != p.Revision) {
		return blocked("group_revision_unavailable")
	}
	event.NotificationGroupID, event.GroupRevision = p.ID, p.Revision
	plan.Event = event
	if p.EventType != "" && p.EventType != eventType {
		return blocked("event_type_mismatch")
	}
	group, err := r.Groups.ResolvePublished(ctx, tenant, p.ID, p.Revision)
	if err != nil {
		var storeError *StoreError
		if errors.As(err, &storeError) && storeError.Kind == StoreErrorNotFound {
			return blocked("group_revision_unavailable")
		}
		return plan, ErrGroupResolution
	}
	if group.ID != p.ID || group.Revision != p.Revision || !group.Enabled {
		return blocked("group_revision_unavailable")
	}
	return r.planBindings(ctx, tenant, event, group, eventType, newBindingReport())
}

type bindingCatalog interface {
	GetInstance(context.Context, string, string) (contract.InstanceView, error)
	GetTemplateVersion(context.Context, string, string) (TemplateVersion, error)
	ResolveRecipientGroup(context.Context, string, string, string, MemberResolver) (RecipientGroupResolution, error)
}

func (r *SourceResolver) planBindings(ctx context.Context, tenant string, event contract.SourceEventV1, group contract.GroupView, eventType string, report *bindingReport) (SourceAcceptancePlan, error) {
	plan := SourceAcceptancePlan{Event: event}
	blocked := func(reason string) (SourceAcceptancePlan, error) {
		plan.Deliveries = nil
		plan.BlockedReason = reason
		return plan, nil
	}
	var err error
	cache := map[[2]string]RecipientGroupResolution{}
	if len(group.Bindings) == 0 {
		return blocked("group_has_no_targets")
	}
	// Count the array brackets and commas as well as the encoded deliveries.
	size := 2
	seen := map[string]bool{}
	for index, binding := range group.Bindings {
		report.field = "bindings[" + itoa(index) + "]"
		skipRecipient := func(reason string, position int, member string) {
			plan.RecipientIssues = append(plan.RecipientIssues, contract.RecipientIssue{Binding: index + 1, Member: position, Reason: reason})
			report.Errors = append(report.Errors, bindingIssue{Reason: reason, Field: report.field + ".recipientSource", MemberID: member})
		}
		if binding.BindingID == "" || binding.InstanceID == "" {
			return blocked("invalid_group_binding")
		}
		var source recipientBinding
		var contentSpec contentBinding
		if contract.DecodeStrictJSON(binding.RecipientSource, &source) != nil || contract.DecodeStrictJSON(binding.ContentBinding, &contentSpec) != nil {
			return blocked("invalid_group_binding")
		}
		if !validReferenceShapes(source, contentSpec) {
			return blocked("invalid_group_binding")
		}
		catalog, _ := r.Groups.(bindingCatalog)
		var channel contract.Channel
		if source.Kind == "recipientGroup" || contentSpec.Kind == "templateVersion" {
			if catalog == nil {
				return plan, ErrGroupResolution
			}
			instance, e := catalog.GetInstance(ctx, tenant, binding.InstanceID)
			var storageErr *StoreError
			if e != nil && (!errors.As(e, &storageErr) || storageErr.Kind != StoreErrorNotFound) {
				return SourceAcceptancePlan{Event: event}, ErrGroupResolution
			}
			if e != nil || !instance.Enabled || instance.ID != binding.InstanceID {
				return blocked("binding_target_unavailable")
			}
			channel = instance.Channel
			if channel != contract.ChannelEmail && channel != contract.ChannelSMS && channel != contract.ChannelVoice {
				return blocked("channel_mismatch")
			}
		}
		targets := []contract.Recipient{}
		switch source.Kind {
		case "recipientGroup":
			key := [2]string{source.GroupID, string(channel)}
			res, ok := cache[key]
			if !ok {
				res, err = catalog.ResolveRecipientGroup(ctx, tenant, source.GroupID, string(channel), r.Members)
				if errors.Is(err, errLegacyDirectoryScopeForbidden) {
					return blocked("member_scope_forbidden")
				}
				if err != nil {
					return bindingLookupFailure(err, "recipient_group_unavailable", blocked)
				}
				cache[key] = res
			}
			if v, ok := report.GroupVersions[source.GroupID]; ok && v != res.Version {
				return plan, ErrGroupResolution
			}
			report.GroupVersions[source.GroupID] = res.Version
			for _, m := range res.Missing {
				skipRecipient(m.Reason, m.position, m.ID)
			}
			if len(res.Targets) == 0 && len(res.Missing) == 0 {
				skipRecipient("missing_address", 0, "")
			}
			targets = res.Targets
		case "literal":
			if source.Recipient == nil || source.UserID != nil || source.ContactField != nil {
				return blocked("invalid_group_binding")
			}
			targets = append(targets, *source.Recipient)
		case "member":
			if source.Recipient != nil || source.UserID == nil || source.ContactField == nil || strings.TrimSpace(*source.UserID) == "" {
				return blocked("invalid_group_binding")
			}
			if *source.ContactField == "applicationUserId" {
				return blocked("legacy_app_not_migratable")
			}
			if (*source.ContactField != "email" && *source.ContactField != "phone" && *source.ContactField != "appDevice") || r.Members == nil {
				return blocked("member_contact_unavailable")
			}
			targets, err = r.Members.ResolveMember(ctx, tenant, *source.UserID, *source.ContactField)
			if errors.Is(err, errLegacyDirectoryScopeForbidden) {
				return blocked("member_scope_forbidden")
			}
			if err != nil && !errors.Is(err, errContactMissing) {
				return SourceAcceptancePlan{Event: event}, ErrGroupResolution
			}
			if err != nil || len(targets) == 0 {
				reason := "missing_address"
				if *source.ContactField == "appDevice" {
					reason = "app_no_active_devices"
				}
				skipRecipient(reason, 0, *source.UserID)
				targets = nil
				err = nil
			}
			for _, target := range targets {
				if target.Kind != *source.ContactField && !(*source.ContactField == "appDevice" && target.Kind == "user_id") {
					return blocked("member_contact_unavailable")
				}
			}
		default:
			return blocked("invalid_group_binding")
		}
		var content contract.Content
		if contentSpec.Kind == "templateVersion" {
			v, e := catalog.GetTemplateVersion(ctx, tenant, contentSpec.VersionID)
			if e != nil {
				return bindingLookupFailure(e, "template_version_unavailable", blocked)
			}
			if v.Channel != channel {
				return blocked("channel_mismatch")
			}
			if v.EventType != eventType {
				return blocked("event_type_mismatch")
			}
			title, text, e := v.Render(channel, event.Payload)
			if e != nil {
				return blocked("missing_variable")
			}
			content = contract.Content{Kind: "text", Text: &text}
			if channel == contract.ChannelEmail {
				content.Title = &title
			}
		} else {
			content, err = resolveBindingContent(contentSpec, event.Payload)
		}
		if err != nil {
			return blocked("template_variable_unavailable")
		}
		for _, target := range targets {
			delivery := contract.SubmitDelivery{InstanceID: binding.InstanceID, Recipient: target, Content: content}
			if strings.TrimSpace(target.Address) == "" || ((target.Kind == "email" || target.Kind == "phone") && !validCatalogAddress(target.Kind, target.Address)) {
				skipRecipient("invalid_address", 0, "")
				continue
			}
			wire, e := json.Marshal(delivery)
			if e != nil {
				return SourceAcceptancePlan{Event: event}, ErrGroupResolution
			}
			if seen[string(wire)] {
				report.Deduplicated++
				continue
			}
			if err := r.ValidateTarget(ctx, tenant, delivery); err != nil {
				var failure *CoreFailure
				if errors.As(err, &failure) {
					if failure.Status >= 500 {
						return SourceAcceptancePlan{Event: event}, ErrGroupResolution
					}
					if failure.Reason == "recipient_invalid" {
						skipRecipient("invalid_address", 0, "")
						continue
					}
				}
				var storeError *StoreError
				if errors.As(err, &storeError) && (storeError.Kind == StoreErrorUnavailable || storeError.Kind == StoreErrorProtectorMissing) {
					return SourceAcceptancePlan{Event: event}, ErrGroupResolution
				}
				return blocked("binding_target_unavailable")
			}
			if len(plan.Deliveries) >= 500 {
				return blocked("target_limit_exceeded")
			}
			if len(plan.Deliveries) > 0 {
				size++
			}
			size += len(wire)
			if size > 1<<20 {
				return blocked("expanded_intent_limit_exceeded")
			}
			seen[string(wire)] = true
			plan.Deliveries = append(plan.Deliveries, delivery)
		}
	}
	if len(plan.Deliveries) == 0 {
		if len(plan.RecipientIssues) > 0 {
			return blocked(plan.RecipientIssues[0].Reason)
		}
		return blocked("group_has_no_targets")
	}
	return plan, nil
}

var placeholder = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.$-]+)\s*\}\}`)

func renderNotificationText(template string, payload contract.SourceEventPayload) (string, error) {
	indices := placeholder.FindAllStringSubmatchIndex(template, -1)
	var out strings.Builder
	last := 0
	for _, index := range indices {
		literal := template[last:index[0]]
		if strings.Contains(literal, "{{") || strings.Contains(literal, "}}") {
			return "", ErrGroupResolution
		}
		out.WriteString(literal)
		value, ok := notificationVariable(template[index[2]:index[3]], payload)
		if !ok {
			return "", ErrGroupResolution
		}
		var text string
		if json.Unmarshal(value, &text) != nil {
			var scalar any
			if json.Unmarshal(value, &scalar) != nil || scalar == nil {
				return "", ErrGroupResolution
			}
			switch scalar.(type) {
			case bool, float64:
				text = string(value)
			default:
				return "", ErrGroupResolution
			}
		}
		if out.Len()+len(text) > 64<<10 {
			return "", ErrGroupResolution
		}
		out.WriteString(text)
		last = index[1]
	}
	if out.Len()+len(template[last:]) > 64<<10 {
		return "", ErrGroupResolution
	}
	if strings.Contains(template[last:], "{{") || strings.Contains(template[last:], "}}") {
		return "", ErrGroupResolution
	}
	out.WriteString(template[last:])
	return out.String(), nil
}

func notificationVariable(name string, payload contract.SourceEventPayload) (json.RawMessage, bool) {
	if raw, ok := payload.Variables[name]; ok {
		return append(json.RawMessage(nil), raw...), true
	}
	name = strings.TrimPrefix(name, "$.")
	name = strings.TrimPrefix(name, "payload.")
	switch name {
	case "subject":
		raw, _ := json.Marshal(payload.Subject)
		return raw, true
	case "text":
		raw, _ := json.Marshal(payload.Text)
		return raw, true
	case "legacyAlertJson":
		if payload.LegacyAlertJSON != nil {
			raw, _ := json.Marshal(payload.LegacyAlertJSON)
			return raw, true
		}
	}
	name = strings.TrimPrefix(name, "variables.")
	if raw, ok := payload.Variables[name]; ok {
		return append(json.RawMessage(nil), raw...), true
	}
	parts := strings.Split(name, ".")
	if len(parts) == 0 {
		return nil, false
	}
	raw, ok := payload.Variables[parts[0]]
	if !ok {
		return nil, false
	}
	for _, part := range parts[1:] {
		var object map[string]json.RawMessage
		if json.Unmarshal(raw, &object) != nil {
			return nil, false
		}
		raw, ok = object[part]
		if !ok {
			return nil, false
		}
	}
	return append(json.RawMessage(nil), raw...), true
}

func resolveBindingContent(binding contentBinding, payload contract.SourceEventPayload) (contract.Content, error) {
	content := contract.Content{Kind: binding.Kind, Title: binding.Title}
	if binding.Title != nil {
		rendered, err := renderNotificationText(*binding.Title, payload)
		if err != nil {
			return content, err
		}
		content.Title = &rendered
	}
	switch binding.Kind {
	case "text":
		if binding.Title == nil || binding.Text == nil || binding.TemplateID != nil || binding.Locale != nil || binding.ParamsMapping != nil {
			return content, ErrGroupResolution
		}
		rendered, err := renderNotificationText(*binding.Text, payload)
		if err != nil || strings.TrimSpace(rendered) == "" {
			return content, ErrGroupResolution
		}
		content.Text = &rendered
	case "template":
		if binding.Title != nil || binding.Text != nil || binding.TemplateID == nil || strings.TrimSpace(*binding.TemplateID) == "" || binding.Locale == nil || binding.ParamsMapping == nil {
			return content, ErrGroupResolution
		}
		params := map[string]json.RawMessage{}
		for key, path := range *binding.ParamsMapping {
			raw, ok := notificationVariable(path, payload)
			if key == "" || !ok {
				return content, ErrGroupResolution
			}
			params[key] = raw
		}
		content.Template = &contract.TemplateContent{ID: *binding.TemplateID, Locale: binding.Locale, Params: params}
	default:
		return content, ErrGroupResolution
	}
	return content, nil
}
