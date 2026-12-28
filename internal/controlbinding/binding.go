// Package controlbinding validates explicit per-device control declarations.
package controlbinding

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"regexp"
	"strings"
)

type Item struct {
	ID               string `json:"id"`
	ReadIdentifier   string `json:"readIdentifier"`
	TargetIdentifier string `json:"targetIdentifier"`
	ValueType        string `json:"valueType"`
	Protocol         string `json:"protocol"`
	Operation        string `json:"operation"`
}
type Bindings struct {
	Version    int    `json:"version"`
	DeviceID   string `json:"deviceId"`
	ConfigID   string `json:"configId"`
	TemplateID string `json:"templateId"`
	Items      []Item `json:"items"`
}
type Document struct {
	Revision        string   `json:"revision"`
	ControlBindings Bindings `json:"controlBindings"`
}
type Execution struct {
	Revision  string `json:"revision"`
	ControlID string `json:"controlId"`
	Value     *bool  `json:"value"`
}
type Field struct{ Identifier, Access, ValueType string }

var ErrInvalid = errors.New("invalid device control declaration")
var identifier = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,63}$")

func valid(s string) bool {
	return identifier.MatchString(s) && s != "__proto__" && s != "constructor" && s != "prototype"
}

// Decode rejects duplicate, unknown or case-folded keys, missing fields and nulls.
func Decode(raw []byte, dst any) error {
	if len(raw) > 32768 || !json.Valid(raw) {
		return ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if !exact(d, reflect.TypeOf(dst).Elem()) {
		return ErrInvalid
	}
	if _, e := d.Token(); e != io.EOF {
		return ErrInvalid
	}
	if json.Unmarshal(raw, dst) != nil {
		return ErrInvalid
	}
	return nil
}
func exact(d *json.Decoder, t reflect.Type) bool {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	v, err := d.Token()
	if err != nil || v == nil {
		return false
	}
	switch t.Kind() {
	case reflect.Struct:
		if v != json.Delim('{') {
			return false
		}
		fields := map[string]reflect.Type{}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			fields[f.Tag.Get("json")] = f.Type
		}
		for d.More() {
			k, e := d.Token()
			if e != nil {
				return false
			}
			name, ok := k.(string)
			ft := fields[name]
			if !ok || ft == nil || !exact(d, ft) {
				return false
			}
			delete(fields, name)
		}
		_, err = d.Token()
		return err == nil && len(fields) == 0
	case reflect.Slice:
		if v != json.Delim('[') {
			return false
		}
		for d.More() {
			if !exact(d, t.Elem()) {
				return false
			}
		}
		_, err = d.Token()
		return err == nil
	default:
		_, nested := v.(json.Delim)
		return !nested
	}
}

// Validate is called against the server's current device and model, never client-provided fields.
func (b Bindings) Validate(device, config, template string, fields []Field) error {
	if device == "" || config == "" || template == "" || b.Version != 1 || b.DeviceID != device || b.ConfigID != config || b.TemplateID != template || b.Items == nil || len(b.Items) > 32 {
		return ErrInvalid
	}
	model := map[string]Field{}
	dup := map[string]bool{}
	for _, f := range fields {
		if _, exists := model[f.Identifier]; exists {
			dup[f.Identifier] = true
		}
		model[f.Identifier] = f
	}
	seen := map[string]bool{}
	for _, x := range b.Items {
		if !valid(x.ID) || !valid(x.ReadIdentifier) || !valid(x.TargetIdentifier) || x.ValueType != "Boolean" || x.Protocol != "mqtt" || x.Operation != "telemetry/control" {
			return ErrInvalid
		}
		for _, key := range []string{"id:" + x.ID, "read:" + x.ReadIdentifier, "target:" + x.TargetIdentifier} {
			if seen[key] {
				return ErrInvalid
			}
			seen[key] = true
		}
		r, w := model[x.ReadIdentifier], model[x.TargetIdentifier]
		if dup[x.ReadIdentifier] || dup[x.TargetIdentifier] || r.ValueType != "Boolean" || w.ValueType != "Boolean" || (r.Access != "R" && r.Access != "RW") || (w.Access != "W" && w.Access != "RW") {
			return ErrInvalid
		}
	}
	return nil
}

func (doc Document) Payload(req Execution) ([]byte, error) {
	if req.Revision == "" || req.Revision != doc.Revision || req.Value == nil || strings.TrimSpace(req.ControlID) == "" {
		return nil, ErrInvalid
	}
	for _, item := range doc.ControlBindings.Items {
		if item.ID == req.ControlID {
			return json.Marshal(map[string]bool{item.TargetIdentifier: *req.Value})
		}
	}
	return nil, ErrInvalid
}
