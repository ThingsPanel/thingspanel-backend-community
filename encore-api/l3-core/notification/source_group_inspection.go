package notification

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"encore.app/l3-core/notification/contract"
)

// This private deployment adapter exposes only the safe fields needed to
// compare a legacy group with a published native revision before source CAS.
type sourceGroupInspection struct {
	SourceDeploymentID string                     `json:"sourceDeploymentId"`
	TenantID           string                     `json:"tenantId"`
	Group              sourceInspectionGroup      `json:"group"`
	Instances          []sourceInspectionInstance `json:"instances"`
	Plugins            []sourceInspectionPlugin   `json:"plugins"`
}
type sourceInspectionGroup struct {
	EventType string                  `json:"eventType,omitempty"`
	ID        string                  `json:"id"`
	Enabled   bool                    `json:"enabled"`
	Revision  int64                   `json:"revision"`
	Bindings  []contract.GroupBinding `json:"bindings"`
}
type sourceInspectionInstance struct {
	ID                   string                     `json:"id"`
	PluginRegistrationID string                     `json:"pluginRegistrationId"`
	Channel              contract.Channel           `json:"channel"`
	Enabled              bool                       `json:"enabled"`
	Config               map[string]json.RawMessage `json:"config"`
	SecretState          map[string]bool            `json:"secretState"`
	ProviderIdentity     map[string]string          `json:"providerIdentity"`
	ConfigVersion        int64                      `json:"configVersion"`
}
type sourceInspectionPlugin struct {
	ID            string `json:"id"`
	PluginID      string `json:"pluginId"`
	PluginVersion string `json:"pluginVersion"`
	Enabled       bool   `json:"enabled"`
}

// A fixed group revision may mix unrestricted content with a single template
// purpose. Never infer the purpose from the editable template or its latest revision.
func snapshotEventType(ctx context.Context, tenant string, bindings []contract.GroupBinding, lookup func(context.Context, string, string) (TemplateVersion, error)) (string, error) {
	purpose := ""
	seen := make(map[string]bool)
	for _, b := range bindings {
		var content contentBinding
		if contract.DecodeStrictJSON(b.ContentBinding, &content) != nil {
			return "", coreFailure(400, "invalid_content_binding")
		}
		switch content.Kind {
		case "text", "template":
			if content.VersionID != "" {
				return "", coreFailure(400, "invalid_content_binding")
			}
			continue
		case "templateVersion":
			if content.VersionID == "" {
				return "", coreFailure(400, "invalid_content_binding")
			}
		default:
			return "", coreFailure(400, "invalid_content_binding")
		}
		if seen[content.VersionID] {
			continue
		}
		version, err := lookup(ctx, tenant, content.VersionID)
		if err != nil {
			return "", err
		}
		if version.TemplateVersionID != content.VersionID || (version.EventType != "alarm" && version.EventType != "direct") || (purpose != "" && purpose != version.EventType) {
			return "", coreFailure(409, "event_type_mismatch")
		}
		purpose = version.EventType
		seen[content.VersionID] = true
	}
	return purpose, nil
}

func (h *NotificationHTTPHandler) serveSourceGroupInspection(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/api/v1/notification-source/group-snapshots/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		return false
	}
	principal, err := h.Verifier.VerifySourceProjection(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		writeNotificationFailure(w, r, coreFailure(401, "source_authentication_required"))
		return true
	}
	id, err := managementPathID(r.URL.Path, prefix)
	query := r.URL.Query()
	valid := r.Method == http.MethodGet && r.ContentLength == 0 && len(query) == 2 && len(query["tenantId"]) == 1 && len(query["groupRevision"]) == 1
	revision, parseErr := strconv.ParseInt(query.Get("groupRevision"), 10, 64)
	if err != nil || !valid || parseErr != nil || revision < 1 || !validDirectoryPart(query.Get("tenantId")) {
		writeNotificationFailure(w, r, coreFailure(400, "invalid_query"))
		return true
	}
	tenant := query.Get("tenantId")
	if principal.DeploymentID == "" || !containsString(principal.TenantIDs, tenant) {
		writeNotificationFailure(w, r, coreFailure(403, "source_scope_mismatch"))
		return true
	}
	if h.Store == nil {
		writeNotificationFailure(w, r, coreFailure(503, "notification_unavailable"))
		return true
	}
	group, err := h.Store.GetGroupRevision(r.Context(), tenant, id, revision)
	if err != nil {
		writeNotificationFailure(w, r, err)
		return true
	}
	if !group.Enabled {
		writeNotificationFailure(w, r, coreFailure(404, "not_found"))
		return true
	}
	eventType, err := snapshotEventType(r.Context(), tenant, group.Bindings, h.Store.GetTemplateVersion)
	if err != nil {
		writeNotificationFailure(w, r, err)
		return true
	}
	result := sourceGroupInspection{SourceDeploymentID: principal.DeploymentID, TenantID: tenant, Group: sourceInspectionGroup{EventType: eventType, ID: group.ID, Enabled: group.Enabled, Revision: group.Revision, Bindings: group.Bindings}, Instances: []sourceInspectionInstance{}, Plugins: []sourceInspectionPlugin{}}
	instances, plugins := map[string]bool{}, map[string]bool{}
	for _, binding := range group.Bindings {
		if instances[binding.InstanceID] {
			continue
		}
		instance, err := h.Store.GetInstance(r.Context(), tenant, binding.InstanceID)
		if err != nil {
			writeNotificationFailure(w, r, err)
			return true
		}
		if !instance.Enabled {
			writeNotificationFailure(w, r, coreFailure(404, "not_found"))
			return true
		}
		instances[instance.ID] = true
		result.Instances = append(result.Instances, sourceInspectionInstance{instance.ID, instance.PluginRegistrationID, instance.Channel, instance.Enabled, instance.Config, instance.SecretState, instance.ProviderIdentity, instance.ConfigVersion})
		if plugins[instance.PluginRegistrationID] {
			continue
		}
		plugin, err := h.Store.GetPlugin(r.Context(), tenant, instance.PluginRegistrationID)
		if err != nil {
			writeNotificationFailure(w, r, err)
			return true
		}
		if !plugin.Enabled {
			writeNotificationFailure(w, r, coreFailure(404, "not_found"))
			return true
		}
		plugins[plugin.ID] = true
		result.Plugins = append(result.Plugins, sourceInspectionPlugin{plugin.ID, plugin.PluginID, plugin.PluginVersion, plugin.Enabled})
	}
	sort.Slice(result.Instances, func(i, j int) bool { return result.Instances[i].ID < result.Instances[j].ID })
	sort.Slice(result.Plugins, func(i, j int) bool { return result.Plugins[i].ID < result.Plugins[j].ID })
	writeManagementSuccess(w, r, http.StatusOK, result)
	return true
}
