package notification

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"encore.app/l3-core/notification/contract"
)

// GenericBindingValidationV1 never permits a provider send operation.
type GenericBindingValidationV1 struct {
	APIVersion    string                   `json:"api_version"`
	TenantID      string                   `json:"tenant_id"`
	InstanceID    string                   `json:"instance_id"`
	ConfigVersion int64                    `json:"config_version"`
	Config        json.RawMessage          `json:"config"`
	Recipient     contract.Recipient       `json:"recipient"`
	Content       contract.PluginContentV1 `json:"content"`
}

// ValidateGenericBinding is gated by the locally verified catalog capability.
func (c *SafePluginClient) ValidateGenericBinding(ctx context.Context, runtime PluginRuntime, request GenericBindingValidationV1, declared bool) (contract.PluginValidateResultV1, error) {
	var result contract.PluginValidateResultV1
	if !declared || !validGenericOrigin(runtime.Origin) || request.APIVersion != "1.0" {
		return result, ErrPluginManifest
	}
	endpoint, err := pluginEndpoint(runtime.Origin, "/v1/validate-binding", c.options)
	if err != nil {
		return result, err
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return result, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(raw))
	if err != nil || setPluginBearer(req, runtime.AuthSecret) != nil {
		return result, ErrPluginEndpoint
	}
	req.Header.Set("Content-Type", "application/json")
	client := c.client(endpoint)
	defer client.CloseIdleConnections()
	res, err := client.Do(req)
	if err != nil {
		return result, ErrPluginEndpoint
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || !contentTypeJSON(res.Header.Get("Content-Type")) {
		return result, ErrPluginEndpoint
	}
	body, err := readBounded(res.Body, 64<<10)
	if err != nil || contract.DecodeStrictJSON(body, &result) != nil {
		return result, ErrPluginManifest
	}
	return result, nil
}

func (s *Store) validateGenericPolicy(ctx context.Context, tenant string, instance contract.InstanceView, a recipientBinding, c contentBinding) error {
	if s.genericBindingClient == nil || a.Kind != "literal" || a.Recipient == nil {
		return ErrPluginManifest
	}
	runtime, err := s.ResolveRegistrationRuntime(ctx, tenant, instance.PluginRegistrationID)
	if err != nil {
		return err
	}
	config, err := s.ResolveInstanceConfig(ctx, tenant, instance.ID, instance.ConfigVersion)
	if err != nil {
		return err
	}
	content := contract.PluginContentV1{Kind: c.Kind, Title: c.Title, Text: c.Text}
	if c.Kind == "template" && c.TemplateID != nil {
		params := make(map[string]json.RawMessage)
		if c.ParamsMapping != nil {
			for key, value := range *c.ParamsMapping {
				encoded, _ := json.Marshal(value)
				params[key] = encoded
			}
		}
		content.Template = &contract.PluginTemplateV1{ID: *c.TemplateID, Locale: c.Locale, Params: params}
	}
	result, err := s.genericBindingClient.ValidateGenericBinding(ctx, runtime, GenericBindingValidationV1{APIVersion: "1.0", TenantID: tenant, InstanceID: instance.ID, ConfigVersion: instance.ConfigVersion, Config: config, Recipient: *a.Recipient, Content: content}, true)
	if err != nil {
		return err
	}
	if !result.Valid {
		return ErrPluginManifest
	}
	return nil
}
