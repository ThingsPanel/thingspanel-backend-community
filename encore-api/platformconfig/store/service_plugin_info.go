package store

import (
	"context"
	"errors"

	"gorm.io/gorm"
)

// ServicePluginInfo contains only the navigation fields used on the device join page.
// Service configuration can include private plugin endpoints and credentials.
type ServicePluginInfo struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	ServiceIdentifier string `json:"service_identifier"`
	ServiceType       int    `json:"service_type"`
}

func (s *LoginStore) ServicePluginByIdentifier(ctx context.Context, identifier string) (*ServicePluginInfo, error) {
	if identifier == "MQTT" {
		return &ServicePluginInfo{Name: "MQTT", ServiceIdentifier: "MQTT", ServiceType: 1}, nil
	}
	var info ServicePluginInfo
	err := s.db.WithContext(ctx).Table("service_plugins").Select("id,name,service_identifier,service_type").Where("service_identifier = ?", identifier).Order("id").Take(&info).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &info, nil
}
