package runtimeowner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
)

func configurationFixture(generation int64, topic string) *NativeRuntimeConfiguration {
	value := map[string]any{"model": map[string]any{"modelId": "11111111-1111-4111-8111-111111111111", "snapshotId": "22222222-2222-4222-8222-222222222222", "publishedRevision": 3}, "deviceKind": "standalone", "access": map[string]any{"mode": "direct", "protocol": "mqtt", "connectionDirection": "device_to_platform", "parameters": map[string]any{}, "credentialPolicy": map[string]any{"kind": "none", "autoRegister": false}, "onlinePolicy": map[string]any{"mode": "transport", "timeoutSeconds": 60}}, "topicMappings": []any{map[string]any{"name": "temperature", "direction": "up", "sourceTopic": topic, "targetTopic": "devices/telemetry", "priority": 100, "enabled": true}}, "processingScripts": []any{map[string]any{"name": "temperature transform", "phase": "telemetry_up", "language": "lua", "entrypoint": "encodeInp", "content": "function encodeInp(msg, topic) local json=require('json');local d=json.decode(msg);d.temperature=d.temperature+1;return json.encode(d) end", "enabled": true}}}
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return &NativeRuntimeConfiguration{Generation: generation, Digest: hex.EncodeToString(sum[:]), Configuration: raw}
}
func TestNativeRuntimeConfigurationValidation(t *testing.T) {
	good := configurationFixture(1, "qa/{device_number}/up")
	if _, err := validateNativeRuntimeConfiguration(good); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"unscoped", "digest", "trailing", "foreign", "subdevice", "unknown", "mapping", "auto-register", "credential-policy", "transport-timeout", "parameters"} {
		t.Run(mode, func(t *testing.T) {
			in := *good
			var value map[string]any
			_ = json.Unmarshal(in.Configuration, &value)
			switch mode {
			case "unscoped":
				value["topicMappings"].([]any)[0].(map[string]any)["sourceTopic"] = "qa/shared/up"
			case "digest":
				in.Digest = "bad"
			case "trailing":
				in.Configuration = append(in.Configuration, []byte(" {}")...)
			case "foreign":
				value["access"].(map[string]any)["providerId"] = "foreign"
			case "subdevice":
				value["deviceKind"] = "subdevice"
			case "unknown":
				value["access"].(map[string]any)["protocol"] = "unknown"
			case "auto-register":
				value["access"].(map[string]any)["credentialPolicy"].(map[string]any)["autoRegister"] = true
			case "credential-policy":
				value["access"].(map[string]any)["credentialPolicy"].(map[string]any)["kind"] = "token"
			case "transport-timeout":
				value["access"].(map[string]any)["onlinePolicy"].(map[string]any)["timeoutSeconds"] = 61
			case "parameters":
				value["access"].(map[string]any)["parameters"] = map[string]any{"interval": 5}
			case "mapping":
				value["topicMappings"].([]any)[0].(map[string]any)["targetTopic"] = "$SYS/private"
			}
			if mode != "digest" && mode != "trailing" {
				in.Configuration, _ = json.Marshal(value)
				sum := sha256.Sum256(in.Configuration)
				in.Digest = hex.EncodeToString(sum[:])
			}
			if _, err := validateNativeRuntimeConfiguration(&in); !errors.Is(err, ErrNativeRegistrationInvalid) {
				t.Fatalf("accepted %s: %v", mode, err)
			}
		})
	}
}

func TestGatewayRequiresFrozenDirectMQTT(t *testing.T) {
	for _, protocol := range []string{"mqtt", "MODBUS_TCP"} {
		in := configurationFixture(1, "qa/{device_number}/up")
		var v map[string]any
		if err := json.Unmarshal(in.Configuration, &v); err != nil {
			t.Fatal(err)
		}
		v["deviceKind"] = "gateway"
		v["access"].(map[string]any)["protocol"] = protocol
		in.Configuration, _ = json.Marshal(v)
		digest := sha256.Sum256(in.Configuration)
		in.Digest = hex.EncodeToString(digest[:])
		cfg, err := validateNativeRuntimeConfiguration(in)
		if protocol == "mqtt" {
			if err != nil || cfg.DeviceKind != "gateway" {
				t.Fatal(err)
			}
		} else if err == nil {
			t.Fatal("accepted connector as direct MQTT")
		}
	}
}
