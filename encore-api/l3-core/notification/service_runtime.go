package notification

import (
	"context"
	"encoding/json"
	"encore.app/internal/authcore"
	"errors"
	"net/netip"
	"os"
	"strings"
)

// initService fails before the service can accept credential-bearing traffic.
// Ordinary Encore development tracing is not a safe profile for notification
// credentials; use the pinned native self-hosted infra profile instead.
func initService() (*Service, error) {
	privacy, err := NewPrivacyGuardFromEnv()
	if err != nil {
		return nil, errors.New("notification privacy configuration is unavailable")
	}
	protector, err := NewAESGCMProtectorFromEnv()
	if err != nil {
		return nil, errors.New("notification snapshot keyring is unavailable")
	}
	store, err := NewStore(StoreOptions{DB: notificationDB.Stdlib(), Protector: protector, RetryPolicy: NewJitteredRetryPolicy()})
	if err != nil {
		return nil, errors.New("notification store is unavailable")
	}
	fixture := os.Getenv("NOTIFICATION_FIXTURE_MODE") == "1"
	base := strings.TrimSpace(os.Getenv("NOTIFICATION_LEGACY_BASE_URL"))
	var sessions UserSessionChecker
	if authcore.Enabled() {
		sessions = nativeSessionChecker{}
	} else {
		sessions, err = NewLegacySessionChecker(base, LegacySessionOptions{TestMode: fixture, AllowHTTPTestEndpoint: fixture})
	}
	if err != nil {
		return nil, errors.New("notification session endpoint is unavailable")
	}
	var directory *LegacyDirectoryReader
	readerToken := os.Getenv("NOTIFICATION_LEGACY_READER_TOKEN")
	readerDeployment := os.Getenv("NOTIFICATION_SOURCE_DEPLOYMENT_ID")
	if readerToken != "" || readerDeployment != "" {
		directory, err = NewLegacyDirectoryReader(base, readerToken, readerDeployment, LegacySessionOptions{TestMode: fixture, AllowHTTPTestEndpoint: fixture})
		if err != nil {
			return nil, errors.New("notification legacy directory configuration is unavailable")
		}
	}
	serviceToken := os.Getenv("NOTIFICATION_SERVICE_TOKEN")
	if directory == nil || serviceToken == readerToken || !validateManagedServiceConfig(serviceToken, readerDeployment) {
		return nil, errors.New("notification service identity is unavailable")
	}
	store.managedSourceFingerprint = serviceFingerprint(serviceToken)
	store.managedSourceDeployment = readerDeployment
	managedSources := &managedSourceHandler{store: store, token: serviceToken, deployment: readerDeployment, directory: directory, ready: privacy.Check}
	var origins []string
	if raw := os.Getenv("NOTIFICATION_PLUGIN_ALLOWED_ORIGINS"); raw != "" {
		if len(raw) > 64<<10 || json.Unmarshal([]byte(raw), &origins) != nil || len(origins) > 128 {
			return nil, errors.New("notification plugin allowlist is invalid")
		}
	}
	var cidrs []netip.Prefix
	if raw := os.Getenv("NOTIFICATION_PLUGIN_ALLOWED_CIDRS"); raw != "" {
		var values []string
		if len(raw) > 64<<10 || json.Unmarshal([]byte(raw), &values) != nil || len(values) > 64 {
			return nil, errors.New("notification plugin network policy is invalid")
		}
		for _, value := range values {
			prefix, err := netip.ParsePrefix(value)
			if err != nil {
				return nil, errors.New("notification plugin network policy is invalid")
			}
			cidrs = append(cidrs, prefix)
		}
	}
	pluginHTTP, err := NewSafePluginClient(PluginHTTPOptions{TestMode: fixture, AllowHTTPTestOrigin: fixture, AllowedOrigins: origins, AllowedCIDRs: cidrs})
	if err != nil {
		return nil, errors.New("notification plugin transport is unavailable")
	}
	store.genericBindingClient = pluginHTTP
	options := ManagementOptions{TestMode: fixture, AllowHTTPTestOrigin: fixture}
	if directory != nil {
		options.TenantDirectory = directory
	}
	management, err := NewManagementService(store, store, store, store, store, sessions, pluginHTTP, protector, privacy, options)
	if err != nil {
		return nil, errors.New("notification management is unavailable")
	}
	if err := management.bootstrapBuiltinPlugins(context.Background(), os.Getenv); err != nil {
		return nil, err
	}
	validator := &TargetValidator{Instances: store, Plugins: store}
	planner := &SourceResolver{Groups: store, Policies: store, ValidateTarget: validator.Validate}
	if directory != nil {
		planner.Members = directory
	}
	core := &Core{Store: store, Planner: planner, ValidateTarget: validator.Validate}
	api := &NotificationHTTPHandler{Verifier: management, Core: core, Store: store, Management: NewManagementHTTPHandler(management), Ready: privacy.Check}
	worker, err := NewWorker(WorkerOptions{Store: store, Sender: &InstancePluginSender{Client: pluginHTTP, Runtimes: store}})
	if err != nil {
		return nil, errors.New("notification worker is unavailable")
	}
	if err := worker.Start(context.Background()); err != nil {
		return nil, errors.New("notification worker could not start")
	}
	verificationToken := os.Getenv("NOTIFICATION_VERIFICATION_TOKEN")
	if verificationToken == serviceToken || verificationToken == readerToken {
		verificationToken = ""
	}
	verification := &verificationHandler{
		token: verificationToken, deployment: readerDeployment, ready: privacy.Check,
		origin:      os.Getenv("NOTIFICATION_DEFAULT_SMTP_PLUGIN_ORIGIN"),
		config:      json.RawMessage(strings.TrimSpace(os.Getenv("NOTIFICATION_VERIFICATION_SMTP_CONFIG"))),
		loadMailbox: store.verificationMailbox,
		claim:       store.claimVerification, send: pluginHTTP.SendInstance,
	}
	return &Service{api: api, store: store, worker: worker, managedSources: managedSources, verification: verification}, nil
}

func (management *ManagementService) bootstrapBuiltinPlugins(ctx context.Context, getenv func(string) string) error {
	bootstrap, err := defaultSMTPBootstrapConfigFromEnv(getenv)
	if err != nil {
		return errors.New("notification default SMTP bootstrap configuration is invalid")
	}
	if err := management.BootstrapDefaultSMTP(ctx, bootstrap); err != nil {
		return errors.New("notification default SMTP bootstrap failed")
	}
	appPush, err := defaultPluginConfigFromEnv(getenv, "NOTIFICATION_DEFAULT_UNIPUSH")
	if err != nil {
		return errors.New("notification default UniPush configuration is invalid")
	}
	if err := management.bootstrapOfficialPlugin(ctx, appPush, "thingspanel.unipush", "default-unipush-bootstrap-v1", "platform-default-unipush-bootstrap"); err != nil {
		return errors.New("notification default UniPush bootstrap failed")
	}
	webhook, err := defaultPluginConfigFromEnv(getenv, "NOTIFICATION_DEFAULT_WEBHOOK")
	if err != nil {
		return errors.New("notification default Webhook configuration is invalid")
	}
	if err := management.bootstrapOfficialPlugin(ctx, webhook, "thingspanel.legacywebhook", "default-webhook-bootstrap-v1", "platform-default-webhook-bootstrap"); err != nil {
		return errors.New("notification default Webhook bootstrap failed")
	}
	return nil
}
