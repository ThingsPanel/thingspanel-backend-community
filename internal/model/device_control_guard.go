package model

import (
	"encoding/json"
	"errors"
	"gorm.io/gorm"
)

// BeforeCreate protects all creation paths, including batch imports and copies.
func (d *Device) BeforeCreate(_ *gorm.DB) error {
	if d.ProtocolConfig != nil {
		var config map[string]json.RawMessage
		if json.Unmarshal([]byte(*d.ProtocolConfig), &config) == nil && config["controlBindings"] != nil {
			return errors.New("controlBindings requires the device control API")
		}
	}
	return nil
}
