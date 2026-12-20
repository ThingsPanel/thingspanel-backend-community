package aliyunsms

import (
	"encore.app/notification-adapters/sdk"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReceiptEndpointIsAuthenticatedAndNeverSends(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-acs-action") != "QuerySendDetails" || r.URL.Query().Get("SendDate") != "20261009" {
			t.Error("expected Shanghai date on read-only query")
		}
		w.Write([]byte(`{"Code":"OK","TotalCount":1,"SmsSendDetailDTOs":{"SmsSendDetailDTO":[{"ErrCode":"DELIVERED","ReceiveDate":"2026-10-09 09:00:10","SendDate":"2026-10-09 09:00:00","PhoneNum":"13800138000","SendStatus":3}]}}`))
	}))
	defer server.Close()
	h, err := sdk.NewHandler("fixture", providerForTest(server, nil), sdk.HandlerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"invalid", "fixture"} {
		req := httptest.NewRequest("POST", "/v1/query-receipt", strings.NewReader(`{"delivery_id":"delivery","provider_message_id":"biz","phone":"13800138000","sent_at":"2026-10-08T17:30:00Z","config":{"access_key_id":"test-ak","access_key_secret":"test-secret"}}`))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if token == "invalid" && w.Code != 401 {
			t.Fatal(w.Code)
		}
		if token == "fixture" && (w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"delivered"`)) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
