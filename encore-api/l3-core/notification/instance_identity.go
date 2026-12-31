package notification

import (
	"encoding/json"
	"encore.app/l3-core/notification/contract"

	"github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification/delivery"
)

func validIdentityFieldDeclarations(fields []string) bool {
	return delivery.ValidIdentityFieldDeclarations(fields)
}

func validateIdentityFieldsPayload(raw []byte) bool {
	return delivery.ValidateIdentityFieldsPayload(raw)
}

func identityFieldsChanged(identityFields []string, before, after map[string]json.RawMessage) (bool, error) {
	return delivery.IdentityFieldsChanged(identityFields, before, after)
}

func completeInstanceConfig(config map[string]json.RawMessage, secrets map[string]string) (map[string]json.RawMessage, error) {
	return delivery.CompleteInstanceConfig(config, secrets)
}

func decodeCompleteInstanceConfig(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var config map[string]json.RawMessage
	if contract.DecodeStrictJSON(raw, &config) != nil || config == nil {
		return nil, ErrManagementInvalid
	}
	return config, nil
}

func applyInstanceConfigPatch(current json.RawMessage, update contract.InstanceUpdate) (map[string]json.RawMessage, error) {
	config, err := decodeCompleteInstanceConfig(current)
	if err != nil {
		return nil, err
	}
	if len(update.ConfigPatch) > 0 {
		config, err = mergeConfigPatchFields(config, update.ConfigPatch)
		if err != nil {
			return nil, ErrManagementInvalid
		}
	}
	if update.Secrets != nil {
		for field, value := range update.Secrets.Set {
			if containsString(update.Secrets.Clear, field) {
				return nil, ErrManagementInvalid
			}
			encoded, err := json.Marshal(value)
			if err != nil {
				return nil, ErrManagementInvalid
			}
			config[field] = encoded
		}
		for _, field := range update.Secrets.Clear {
			delete(config, field)
		}
	}
	return config, nil
}

func instanceIdentityUpdateChanges(identityFields []string, current json.RawMessage, update contract.InstanceUpdate) (bool, error) {
	before, err := decodeCompleteInstanceConfig(current)
	if err != nil {
		return false, err
	}
	after, err := applyInstanceConfigPatch(current, update)
	if err != nil {
		return false, err
	}
	return identityFieldsChanged(identityFields, before, after)
}
