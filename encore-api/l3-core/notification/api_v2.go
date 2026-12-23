package notification

import "net/http"

//encore:api public raw method=POST path=/internal/notification/verification-email
func (s *Service) VerificationEmail(w http.ResponseWriter, r *http.Request) {
	if s.verification == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	s.verification.ServeHTTP(w, r)
}

//encore:api public raw method=POST path=/internal/notification/source-credentials
func (s *Service) ManagedSourceCredentials(w http.ResponseWriter, r *http.Request) {
	if s.managedSources == nil {
		http.Error(w, "notification unavailable", 503)
		return
	}
	s.managedSources.ServeHTTP(w, r)
}

// Auth is checked by the notification principal verifier on each raw route.
// User sessions, source identities and receipt identities have separate scopes.

//encore:api public raw method=GET,POST path=/api/v2/notification-plugins
func (s *Service) PluginsV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=GET,PUT path=/api/v2/notification-plugins/:id
func (s *Service) PluginV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=GET,POST path=/api/v2/notification-instances
func (s *Service) InstancesV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

// The frozen URLs share one native raw family because Encore's route trie
// rejects POST /validate beside POST /:id/test. The handler keeps the exact
// OpenAPI paths, methods and independent permission checks.
//
//encore:api public raw method=GET,POST,PUT,DELETE path=/api/v2/notification-instances/*path
func (s *Service) InstanceRoutesV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

// Platform account operations require SYS_ADMIN and an explicit tenant path.
//
//encore:api public raw method=GET,POST,PUT path=/api/v2/platform/notification-tenants/*path
func (s *Service) PlatformTenantInstanceRoutesV2(w http.ResponseWriter, r *http.Request) {
	s.api.ServeHTTP(w, r)
}

//encore:api public raw method=GET,POST path=/api/v2/notifications
func (s *Service) SubmitV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=GET path=/api/v2/notifications/:id
func (s *Service) NotificationV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=GET path=/api/v2/notification-deliveries
func (s *Service) DeliveriesV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=GET path=/api/v2/notification-deliveries/:id
func (s *Service) DeliveryV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=POST path=/api/v2/notification-ingress/events
func (s *Service) SourceEventV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=POST path=/api/v1/notification-instances/:instance_id/receipts
func (s *Service) ReceiptV1(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=GET,POST path=/api/v2/notification-policy-publications
func (s *Service) PolicyPublicationsV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=GET,PUT path=/api/v2/notification-default-policy
func (s *Service) DefaultPolicyV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=GET,POST path=/api/v2/notification-groups
func (s *Service) GroupsV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=GET,PUT path=/api/v2/notification-groups/:id
func (s *Service) GroupV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=GET,PUT path=/api/v2/notification-plugin-grants
func (s *Service) PluginGrantsV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=GET,PUT path=/api/v2/notification-plugins/:id/settings
func (s *Service) PluginSettingsV2(w http.ResponseWriter, r *http.Request) { s.api.ServeHTTP(w, r) }

//encore:api public raw method=POST path=/api/v2/notification-plugin-installations
func (s *Service) InstallNotificationPlugin(w http.ResponseWriter, r *http.Request) {
	s.api.ServeHTTP(w, r)
}

//encore:api public raw method=POST path=/api/v2/notification-plugin-installations/uninstall
func (s *Service) UninstallNotificationPlugin(w http.ResponseWriter, r *http.Request) {
	s.api.ServeHTTP(w, r)
}

//encore:api public raw method=GET path=/api/v2/notification-plugin-catalog
func (s *Service) NotificationPluginCatalogV2(w http.ResponseWriter, r *http.Request) {
	s.api.ServeHTTP(w, r)
}
