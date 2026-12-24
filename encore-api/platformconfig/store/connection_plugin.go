package store

import (
	"context"
	"database/sql"
	"encoding/json"
)

type ConnectionPlugin struct {
	Host    string `json:"http_address"`
	Address string `json:"access_address"`
}

// Resolve the device's current source configuration. The imported metadata
// alone cannot establish a still-valid protocol or plugin association.
func (s *LoginStore) ConnectionPlugin(ctx context.Context, tenant, device, config, protocol, kind string) (ConnectionPlugin, error) {
	var rows []struct{ ServiceConfig string }
	err := s.db.WithContext(ctx).Raw(`SELECT p.service_config FROM devices d
 JOIN device_configs c ON c.id=d.device_config_id AND c.tenant_id=d.tenant_id
 JOIN service_plugins p ON p.service_identifier=c.protocol_type AND p.service_type=1
 WHERE d.tenant_id=? AND d.id=? AND c.id=? AND c.protocol_type=? AND c.device_type=?
 AND NULLIF(d.parent_id,'') IS NULL AND NULLIF(d.service_access_id,'') IS NULL
 LIMIT 2`, tenant, device, config, protocol, kind).Scan(&rows).Error
	if err != nil {
		return ConnectionPlugin{}, err
	}
	var plugin ConnectionPlugin
	if len(rows) != 1 || json.Unmarshal([]byte(rows[0].ServiceConfig), &plugin) != nil {
		return ConnectionPlugin{}, sql.ErrNoRows
	}
	return plugin, nil
}
