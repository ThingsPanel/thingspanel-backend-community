package dal

import (
	"encoding/json"
	"errors"
	"gorm.io/gorm"
	"strings"
)

func protectDeviceControls(changes map[string]any) error {
	var tests []string
	var args []any
	for _, col := range []string{"device_config_id", "device_number", "parent_id", "access_way"} {
		if value, ok := changes[col]; ok {
			tests = append(tests, col+" IS DISTINCT FROM ?")
			args = append(args, value)
		}
	}
	keep := "protocol_config->'controlBindings' IS NOT NULL"
	if len(tests) > 0 {
		keep += " AND NOT (" + strings.Join(tests, " OR ") + ")"
	}
	if value, ok := changes["protocol_config"]; ok {
		input, valid := value.(*string)
		if !valid || input == nil {
			return errors.New("invalid protocol options")
		}
		var options map[string]json.RawMessage
		merge := "protocol_config::jsonb"
		if json.Unmarshal([]byte(*input), &options) == nil && options != nil {
			if options["controlBindings"] != nil {
				return errors.New("controlBindings requires the device control API")
			}
			merge = "jsonb_set(?::jsonb,'{controlBindings}',protocol_config::jsonb->'controlBindings')"
			args = append(args, *input)
		}
		changes["protocol_config"] = gorm.Expr("CASE WHEN "+keep+" THEN "+merge+" ELSE ?::jsonb END", append(args, *input)...)
	} else if len(tests) > 0 {
		// Moving back to an earlier configuration must not revive its binding.
		changes["protocol_config"] = gorm.Expr("CASE WHEN protocol_config->'controlBindings' IS NULL OR ("+keep+") THEN protocol_config::jsonb ELSE protocol_config::jsonb-'controlBindings' END", args...)
	}
	return nil
}
