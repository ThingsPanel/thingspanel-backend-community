package notification

import (
	"context"
	"encoding/json"

	"encore.app/l3-core/notification/contract"
)

type targetPluginReader interface {
	GetPlugin(context.Context, string, string) (contract.PluginView, error)
}

// TargetValidator uses the registered schema and tenant-scoped instance, never
// a provider name or a network call. Validate/save therefore cannot send.
type TargetValidator struct {
	Instances InstanceRepository
	Plugins   targetPluginReader
}

func (v *TargetValidator) Validate(ctx context.Context, tenant string, delivery contract.SubmitDelivery) error {
	if v == nil || v.Instances == nil || v.Plugins == nil || tenant == "" {
		return coreFailure(503, "notification_unavailable")
	}
	instance, err := v.Instances.GetInstance(ctx, tenant, delivery.InstanceID)
	if err != nil {
		return err
	}
	if instance.ID != delivery.InstanceID || !instance.Enabled {
		return coreFailure(422, "instance_unavailable")
	}
	plugin, err := v.Plugins.GetPlugin(ctx, tenant, instance.PluginRegistrationID)
	if err != nil {
		return err
	}
	if !plugin.Enabled || plugin.ID != instance.PluginRegistrationID {
		return coreFailure(422, "plugin_unavailable")
	}
	channelOK := false
	for _, channel := range plugin.Manifest.Channels {
		if channel == instance.Channel {
			channelOK = true
			break
		}
	}
	if !channelOK {
		return coreFailure(422, "channel_unsupported")
	}
	modeOK := false
	for _, mode := range plugin.Manifest.ContentModes {
		if mode == delivery.Content.Kind {
			modeOK = true
			break
		}
	}
	if !modeOK {
		return coreFailure(422, "content_mode_unsupported")
	}
	if validGenericOrigin(plugin.Origin) {
		if err := validateGenericDeliveryMetadata(ctx, plugin, instance, delivery); err != nil {
			return err
		}
	}
	schema, err := CompileNotificationSchema(plugin.Manifest.RecipientSchema)
	if err != nil {
		return coreFailure(422, "recipient_schema_unsupported")
	}
	raw, err := json.Marshal(delivery.Recipient)
	if err != nil || ValidateNotificationSchema(schema, raw) != nil {
		return coreFailure(422, "recipient_invalid")
	}
	return nil
}

func validateGenericDeliveryMetadata(ctx context.Context, plugin contract.PluginView, instance contract.InstanceView, delivery contract.SubmitDelivery) error {
	_, entries, err := fetchGenericCatalog(ctx)
	if err != nil {
		return coreFailure(503, "plugin_metadata_unavailable")
	}
	for _, entry := range entries {
		if entry.PluginID != plugin.Manifest.PluginID || entry.PluginVersion != plugin.Manifest.PluginVersion {
			continue
		}
		if fixed := entry.UI.Recipient.Fixed; fixed != nil && (string(delivery.Recipient.Kind) != fixed.Kind || delivery.Recipient.Address != fixed.Address) {
			return coreFailure(422, "fixed_recipient_required")
		}
		if key := entry.UI.Templates.ConfigField; key != "" {
			var allowed []string
			if delivery.Content.Kind != "template" || delivery.Content.Template == nil || json.Unmarshal(instance.Config[key], &allowed) != nil || !containsString(allowed, delivery.Content.Template.ID) {
				return coreFailure(422, "template_not_allowed")
			}
		}
		return nil
	}
	return coreFailure(503, "plugin_metadata_unavailable")
}

// Persistence enforces the same target restrictions as the public API, so a
// caller using source plans or internal submissions cannot bypass fixed targets.
func (s *Store) validateGenericPersistedTargets(ctx context.Context, tenant string, deliveries []contract.SubmitDelivery) error {
	for _, delivery := range deliveries {
		db, err := s.database()
		if err != nil {
			return err
		}
		var origin string
		err = db.QueryRowContext(ctx, `SELECT p.origin FROM notification_instances i JOIN notification_instance_configs c ON (c.tenant_id,c.instance_id,c.config_version)=(i.tenant_id,i.id,i.current_config_version) JOIN notification_plugin_registrations p ON p.id=c.plugin_registration_id WHERE i.tenant_id=$1 AND i.id=$2`, tenant, delivery.InstanceID).Scan(&origin)
		if err != nil {
			return err
		}
		if !validGenericOrigin(origin) {
			continue
		}
		instance, err := s.GetInstance(ctx, tenant, delivery.InstanceID)
		if err != nil {
			return err
		}
		plugin, err := s.GetPlugin(ctx, tenant, instance.PluginRegistrationID)
		if err != nil {
			return err
		}
		if validGenericOrigin(plugin.Origin) {
			if err = validateGenericDeliveryMetadata(ctx, plugin, instance, delivery); err != nil {
				return err
			}
		}
	}
	return nil
}
