// Package notificationcutover is used only by the offline cutover command.
package notificationcutover

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type Route struct {
	Alias    string `json:"alias"`
	Policy   string `json:"policy"`
	Revision int64  `json:"revision"`
	Purpose  string `json:"purpose,omitempty"`
}

type Manifest struct {
	Deployment string  `json:"deployment"`
	Tenant     string  `json:"tenant"`
	Default    string  `json:"default"`
	Routes     []Route `json:"routes"`
	Applied    bool    `json:"applied,omitempty"`
}

func (m Manifest) Validate(deployment, tenant string) error {
	if deployment == "" || tenant == "" || m.Deployment != deployment || m.Tenant != tenant || m.Routes == nil {
		return errors.New("deployment, tenant or routes missing or mismatched")
	}
	aliases, ids := map[string]bool{}, map[string]bool{}
	for _, r := range m.Routes {
		if strings.TrimSpace(r.Alias) == "" || strings.TrimSpace(r.Policy) == "" || r.Revision < 1 || aliases[r.Alias] || ids[r.Policy] || (r.Purpose != "" && r.Purpose != "alarm" && r.Purpose != "direct") {
			return errors.New("invalid or ambiguous published route")
		}
		aliases[r.Alias], ids[r.Policy] = true, true
		if r.Policy == m.Default && r.Purpose == "direct" {
			return errors.New("direct policy cannot be the default")
		}
	}
	if m.Default != "" && !ids[m.Default] {
		return errors.New("default is not a verified publication")
	}
	return nil
}

// Rewrite changes only the notification fields. Keep unknown rule fields and
// number precision, and never substitute a default for an unmatched alias.
func (m Manifest) Rewrite(raw []byte, enabled bool) ([]byte, bool, error) {
	var def map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&def); err != nil {
		return nil, false, err
	}
	changed, reselect := false, false
	match := func(obj map[string]any, direct bool) error {
		key, rev, purpose := "notify_policy_id", "notify_revision", "alarm"
		if direct {
			key, rev, purpose = "notification_policy_id", "notification_revision", "direct"
		}
		id, _ := obj[key].(string)
		alias, _ := obj["notify_alias_id"].(string)
		if alias != "" && id != "" || obj["notify_use_default"] == true && (id != "" || alias != "") {
			return errors.New("ambiguous policy choice")
		}
		if id == "" && alias == "" && !direct {
			return nil
		}
		for _, r := range m.Routes {
			if (id != "" && id == r.Policy || alias != "" && alias == r.Alias) && (r.Purpose == "" || r.Purpose == purpose) {
				if pinned, ok := obj[rev]; ok && fmt.Sprint(pinned) != fmt.Sprint(r.Revision) {
					break
				}
				if _, ok := obj[rev]; ok || alias != "" {
					changed = true
					delete(obj, rev)
					delete(obj, "notify_alias_id")
					obj[key] = r.Policy
				}
				return nil
			}
		}
		if enabled {
			return errors.New("active rule has no matching publication and purpose")
		}
		reselect = true
		if direct {
			if id != "" || obj[rev] != nil {
				changed = true
			}
			delete(obj, key)
			delete(obj, rev)
		} else if alias == "" {
			return errors.New("disabled alarm has an unmatched native policy; review before cutover")
		}
		return nil
	}
	if alarm, ok := def["alarm"].(map[string]any); ok {
		if err := match(alarm, false); err != nil {
			return nil, false, err
		}
	}
	var walk func(any) error
	walk = func(value any) error {
		steps, _ := value.([]any)
		for _, v := range steps {
			step, ok := v.(map[string]any)
			if !ok {
				return errors.New("invalid rule step")
			}
			if step["kind"] == "notify" {
				if err := match(step, true); err != nil {
					return err
				}
			}
			if err := walk(step["then"]); err != nil {
				return err
			}
			if err := walk(step["else"]); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(def["steps"]); err != nil {
		return nil, false, err
	}
	if !changed {
		return nil, reselect, nil
	}
	result, err := json.Marshal(def)
	return result, reselect, err
}
