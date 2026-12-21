//go:build ignore

// browser-pack.sh builds this file explicitly in the notification-adapters module.
// Offline-only lifecycle fixture. No provider SDK or external network calls.
package main

import (
	"context"
	"encoding/json"
	"encore.app/notification-adapters/sdk"
	"log"
	"net/http"
	"os"
	"strings"
)

var id, version string

type simulation struct{}

func (simulation) Manifest() sdk.Manifest {
	kind, channel, mode := "chat_id", "im", "text"
	if strings.HasSuffix(id, ".phone") {
		kind, channel, mode = "phone", "sms", "template"
	}
	return sdk.Manifest{APIVersion: "1.0", PluginID: id, PluginVersion: version, Name: "水位模拟机器人", Channels: []string{channel}, ContentModes: []string{mode}, ConfigSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"mode", "token"}, "properties": map[string]any{"mode": map[string]any{"type": "string", "enum": []string{"simulate"}}, "token": map[string]any{"type": "string"}}}, RecipientSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"kind", "address"}, "properties": map[string]any{"kind": map[string]any{"const": kind}, "address": map[string]any{"type": "string"}}}, SecretFields: []string{"token"}}
}
func (simulation) Health(context.Context) error { return nil }
func (simulation) Validate(_ context.Context, r sdk.ValidateRequest) sdk.ValidateResult {
	if r.Config["mode"] != "simulate" || r.Config["token"] != "test-secret" {
		return sdk.ValidateResult{Errors: []sdk.FieldError{{Field: "mode", Code: "simulation_required", Message: "Offline fixture only"}}}
	}
	return sdk.ValidateResult{Valid: true}
}
func (simulation) Send(_ context.Context, r sdk.SendRequest) (sdk.SendResult, error) {
	if r.Config["mode"] != "simulate" || r.Config["token"] != "test-secret" || r.Content.Kind != (simulation{}).Manifest().ContentModes[0] {
		return sdk.SendResult{}, os.ErrInvalid
	}
	log.Printf("SIMULATED_INBOX delivery=%s kind=%s", r.DeliveryID, r.Content.Kind)
	return sdk.SendResult{Outcome: "accepted", DeliveryID: r.DeliveryID, ProviderMessageID: "simulated-" + r.DeliveryID}, nil
}
func main() {
	if len(os.Args) == 2 && os.Args[1] == "manifest" {
		json.NewEncoder(os.Stdout).Encode(simulation{}.Manifest())
		return
	}
	h, err := sdk.NewHandler(os.Getenv("NOTIFICATION_PLUGIN_TOKEN"), simulation{}, sdk.HandlerOptions{})
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(http.ListenAndServe(os.Getenv("NOTIFICATION_PLUGIN_LISTEN"), h))
}
