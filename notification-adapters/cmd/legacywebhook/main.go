package main

import (
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"encore.app/notification-adapters/legacywebhook"
	"encore.app/notification-adapters/sdk"
)

func main() {
	token := os.Getenv("NOTIFICATION_PLUGIN_TOKEN")
	if token == "" {
		log.Fatal("NOTIFICATION_PLUGIN_TOKEN is required")
	}
	origins := splitEnv("NOTIFICATION_LEGACY_WEBHOOK_ALLOWED_ORIGINS")

	var provider sdk.Plugin
	if len(origins) == 0 && os.Getenv("NOTIFICATION_ALLOW_UNCONFIGURED") == "true" {
		provider = sdk.Unconfigured{Definition: (&legacywebhook.Provider{}).Manifest()}
	} else {
		configured, err := legacywebhook.New(origins)
		if err != nil {
			log.Fatal("invalid webhook allowlist configuration")
		}
		provider = configured
	}
	handler, err := sdk.NewHandler(token, provider, sdk.HandlerOptions{AllowedUIOrigins: splitEnv("NOTIFICATION_PLUGIN_UI_ORIGINS")})
	if err != nil {
		log.Fatal("invalid plugin server configuration")
	}
	handler, err = sdk.WithDeploymentSettings(handler, token, os.Getenv("NOTIFICATION_SETTINGS_FILE"), sdk.DeploymentSettings{Address: strings.Join(origins, ",")}, func(settings sdk.DeploymentSettings) (http.Handler, error) {
		if settings.Secret != "" {
			return nil, errors.New("unexpected webhook policy credential")
		}
		origins := strings.Split(settings.Address, ",")
		if len(origins) > 32 {
			return nil, errors.New("too many webhook origins")
		}
		for i := range origins {
			origins[i] = strings.TrimSpace(origins[i])
		}
		configured, err := legacywebhook.New(origins)
		if err != nil {
			return nil, err
		}
		return sdk.NewHandler(token, configured, sdk.HandlerOptions{AllowedUIOrigins: splitEnv("NOTIFICATION_PLUGIN_UI_ORIGINS")})
	})
	if err != nil {
		log.Fatal("cannot load webhook settings")
	}
	address := os.Getenv("NOTIFICATION_PLUGIN_LISTEN")
	if address == "" {
		address = "127.0.0.1:5006"
	}
	server := &http.Server{Addr: address, Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	if err := sdk.Serve(server); err != nil && err != http.ErrServerClosed {
		log.Fatal("plugin server stopped")
	}
}
func splitEnv(key string) []string {
	value := os.Getenv(key)
	if value == "" {
		return nil
	}
	var out []string
	for _, item := range strings.Split(value, ",") {
		if strings.TrimSpace(item) != "" {
			out = append(out, strings.TrimSpace(item))
		}
	}
	return out
}
