package catalog

import "encoding/json"

// Keep marketplace extensions outside the strict HTTP v1 manifest.
type Condition struct {
	Field  string          `json:"field"`
	Equals json.RawMessage `json:"equals"`
}
type Field struct {
	Label       map[string]string `json:"label,omitempty"`
	Description map[string]string `json:"description,omitempty"`
	Order       int               `json:"order,omitempty"`
	ShowWhen    *Condition        `json:"showWhen,omitempty"`
}
type Extensions struct {
	ConfigFields map[string]Field `json:"configFields,omitempty"`
	Recipient    *struct {
		Fixed struct {
			Kind    string `json:"kind"`
			Address string `json:"address"`
		} `json:"fixed"`
	} `json:"recipient,omitempty"`
	Templates *struct {
		ConfigField string `json:"configField"`
	} `json:"templates,omitempty"`
	Simulation *struct {
		ConfigField string          `json:"configField"`
		Equals      json.RawMessage `json:"equals"`
	} `json:"simulation,omitempty"`
	ValidateBinding bool `json:"validateBinding,omitempty"`
	QueryReceipt    bool `json:"queryReceipt,omitempty"`
}

func (e Entry) extensions() (Extensions, bool) {
	var v Extensions
	if len(e.UI) == 0 {
		return v, true
	}
	if string(e.UI) == "null" || decode(e.UI, &v) != nil {
		return v, false
	}
	if v.Recipient != nil {
		f := v.Recipient.Fixed
		if f.Address == "" || len(f.Address) > 512 {
			return v, false
		}
		switch f.Kind {
		case "chat_id", "user_id", "phone", "email", "webhook":
		default:
			return v, false
		}
	}
	if v.Templates != nil && v.Templates.ConfigField == "" || v.Simulation != nil && (v.Simulation.ConfigField == "" || len(v.Simulation.Equals) == 0) {
		return v, false
	}
	for name, f := range v.ConfigFields {
		if name == "" || f.ShowWhen != nil && (f.ShowWhen.Field == "" || len(f.ShowWhen.Equals) == 0) {
			return v, false
		}
	}
	return v, true
}
func (e Entry) CheckManifest(raw []byte) error {
	var m struct {
		ID       string   `json:"plugin_id"`
		Version  string   `json:"plugin_version"`
		API      string   `json:"api_version"`
		Channels []string `json:"channels"`
		Config   struct {
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"config_schema"`
		Capabilities struct {
			Receipts bool `json:"delivery_receipts"`
		} `json:"capabilities"`
	}
	ui, ok := e.extensions()
	if !ok || len(raw) > 65536 || json.Unmarshal(raw, &m) != nil || e.PluginID != m.ID || e.PluginVersion != m.Version || m.API != "1.0" || len(m.Channels) != 1 || m.Channels[0] != e.Channel || m.Capabilities.Receipts != ui.QueryReceipt {
		return ErrInvalid
	}
	props := m.Config.Properties
	if props == nil || ui.Templates != nil && props[ui.Templates.ConfigField] == nil || ui.Simulation != nil && props[ui.Simulation.ConfigField] == nil {
		return ErrInvalid
	}
	for name, f := range ui.ConfigFields {
		if props[name] == nil || f.ShowWhen != nil && props[f.ShowWhen.Field] == nil {
			return ErrInvalid
		}
	}
	return nil
}
