package sdk

import (
	"context"
	"net/http"
	"time"
)

type BindingRequest struct {
	ValidateRequest
	Recipient Recipient `json:"recipient"`
	Content   Content   `json:"content"`
}

// ValidateBinding must be read-only. Never submit a message from this hook.
type BindingValidator interface {
	ValidateBinding(context.Context, BindingRequest) ValidateResult
}
type GenericReceiptQuery struct {
	APIVersion        string         `json:"api_version"`
	DeliveryID        string         `json:"delivery_id"`
	ProviderMessageID string         `json:"provider_message_id"`
	SentAt            time.Time      `json:"sent_at"`
	Recipient         Recipient      `json:"recipient"`
	Config            map[string]any `json:"config"`
}
type GenericReceiptQuerier interface {
	QueryGenericReceipt(context.Context, GenericReceiptQuery) (*Receipt, error)
}

func (h *handler) binding(b BindingValidator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.guard(w, r, http.MethodPost) {
			return
		}
		var q BindingRequest
		if _, err := decodeStrict(r.Body, h.opts.MaxRequestBytes, &q); err != nil || q.APIVersion != APIVersion || q.Config == nil || q.TenantID == "" || q.InstanceID == "" || q.ConfigVersion < 1 || q.Recipient.Kind == "" || q.Recipient.Address == "" || q.Content.Kind == "" {
			h.write(w, 400, ProtocolError{Code: "bad_request", Message: "Invalid binding."})
			return
		}
		v := b.ValidateBinding(r.Context(), q)
		if v.Errors == nil {
			v.Errors = []FieldError{}
		}
		if v.Valid != (len(v.Errors) == 0) {
			h.write(w, 500, ProtocolError{Code: "invalid_plugin_response", Message: "Invalid validation result."})
			return
		}
		h.write(w, 200, v)
	}
}
func (h *handler) genericReceipt(p GenericReceiptQuerier) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.guard(w, r, http.MethodPost) {
			return
		}
		var q GenericReceiptQuery
		if _, err := decodeStrict(r.Body, h.opts.MaxRequestBytes, &q); err != nil || q.APIVersion != APIVersion || q.Config == nil || q.Recipient.Kind == "" || q.Recipient.Address == "" || q.DeliveryID == "" || q.ProviderMessageID == "" || q.SentAt.IsZero() {
			h.write(w, 400, ProtocolError{Code: "bad_request", Message: "Invalid query."})
			return
		}
		event, err := p.QueryGenericReceipt(r.Context(), q)
		if err != nil || event != nil && (event.DeliveryID != q.DeliveryID || event.ProviderMessageID != q.ProviderMessageID) {
			h.write(w, 502, ProtocolError{Code: "query_failed", Message: "Receipt query failed."})
			return
		}
		if event == nil {
			w.WriteHeader(204)
			return
		}
		h.write(w, 200, event)
	}
}
