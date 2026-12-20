package sdk

import (
	"context"
	"net/http"
	"time"
)

type ReceiptQuery struct {
	DeliveryID        string            `json:"delivery_id"`
	ProviderMessageID string            `json:"provider_message_id"`
	Phone             string            `json:"phone"`
	SentAt            time.Time         `json:"sent_at"`
	Config            map[string]string `json:"config"`
}
type ReceiptQuerier interface {
	QueryReceipt(context.Context, ReceiptQuery) (*Receipt, error)
}

func (h *handler) receiptQuery(q ReceiptQuerier) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.guard(w, r, http.MethodPost) {
			return
		}
		var req ReceiptQuery
		if _, err := decodeStrict(r.Body, h.opts.MaxRequestBytes, &req); err != nil || req.DeliveryID == "" || req.ProviderMessageID == "" || req.Phone == "" || req.SentAt.IsZero() {
			h.write(w, 400, ProtocolError{Code: "bad_request", Message: "Invalid receipt query."})
			return
		}
		event, err := q.QueryReceipt(r.Context(), req)
		if err != nil {
			h.write(w, 502, ProtocolError{Code: "query_failed", Message: "Receipt query failed."})
			return
		}
		if event == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		h.write(w, 200, event)
	}
}
