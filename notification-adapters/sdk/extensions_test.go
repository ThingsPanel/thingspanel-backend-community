package sdk_test

import (
	"context"
	"encore.app/notification-adapters/sdk"
	"testing"
)

type extensionFixture struct{ sdk.Plugin }

func (extensionFixture) ValidateBinding(_ context.Context, q sdk.BindingRequest) sdk.ValidateResult {
	return sdk.ValidateResult{Valid: q.Config["count"] != nil}
}
func (extensionFixture) QueryGenericReceipt(_ context.Context, q sdk.GenericReceiptQuery) (*sdk.Receipt, error) {
	return nil, nil
}
func TestOptionalExtensions(t *testing.T) {
	h, err := sdk.NewHandler(token, extensionFixture{}, sdk.HandlerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	common := `{"api_version":"1.0","recipient":{"kind":"chat_id","address":"default"},"config":{"count":5},`
	for path, body := range map[string]string{
		"/v1/validate-binding": common + `"tenant_id":"t","instance_id":"i","config_version":1,"content":{"kind":"text","text":"hello"}}`,
		"/v1/query-receipt":    common + `"delivery_id":"d","provider_message_id":"p","sent_at":"2026-10-01T00:00:00Z"}`,
	} {
		for _, tc := range []struct {
			body, auth string
			want       int
		}{{body, "", 401}, {"{}", "Bearer " + token, 400}, {body, "Bearer " + token, map[string]int{"/v1/validate-binding": 200, "/v1/query-receipt": 204}[path]}} {
			w := call(h, "POST", path, tc.body, tc.auth)
			if w.Code != tc.want {
				t.Errorf("%s got %d %s", path, w.Code, w.Body.String())
			}
		}
	}
}
