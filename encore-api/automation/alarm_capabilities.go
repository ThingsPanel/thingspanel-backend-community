package automation

import "context"

type AlarmCapabilitiesResponse struct {
	TenantID              string `json:"tenant_id"`
	ContinuousLinkedAlarm bool   `json:"continuous_linked_alarm"`
}

//encore:api auth method=GET path=/v1/alarm-capabilities
func (s *Service) AlarmCapabilities(ctx context.Context) (*AlarmCapabilitiesResponse, error) {
	tenant, err := mustTenant()
	if err != nil {
		return nil, err
	}
	rt, err := s.rtOrErr()
	if err != nil {
		return nil, err
	}
	return &AlarmCapabilitiesResponse{TenantID: tenant, ContinuousLinkedAlarm: !rt.Store().MySQL}, nil
}
