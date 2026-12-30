package model

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm/schema"
)

func TestCommunityTemplateRegistrationBoundary(t *testing.T) {
	const input = `{"id":"config","name":"meter","template_secret":"old-secret","auto_register":1}`
	for _, target := range []any{&CreateDeviceConfigReq{}, &UpdateDeviceConfigReq{}, &DeviceConfig{}} {
		if err := json.Unmarshal([]byte(input), target); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(target)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		if string(fields["name"]) != `"meter"` {
			t.Fatalf("ordinary config lost for %T", target)
		}
		for _, key := range []string{"template_secret", "auto_register"} {
			if _, ok := fields[key]; ok {
				t.Fatalf("%T accepts %s", target, key)
			}
		}
	}
	model, err := schema.Parse(&DeviceConfig{}, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"template_secret", "auto_register"} {
		if f := model.LookUpField(key); f != nil && (f.Creatable || f.Updatable || f.Readable) {
			t.Fatalf("live mapping: %s", key)
		}
	}
	encoded, err := json.Marshal(DeviceConfigRsp{DeviceConfig: &DeviceConfig{AutoRegister: 1}})
	if err != nil || strings.Contains(string(encoded), "auto_register") {
		t.Fatal("historical settings exposed in list response")
	}
}
