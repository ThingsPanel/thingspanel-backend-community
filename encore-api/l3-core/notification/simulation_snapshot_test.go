package notification

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"encore.app/l3-core/notification/contract"
)

func TestDeliverySimulationUsesImmutableConfigSnapshot(t *testing.T) {
	for _, pluginID := range []string{"thingspanel.aliyunvoice", "example.simulator"} {
		t.Run(pluginID, func(t *testing.T) {
			store, _ := newMigratedTestStore(t)
			ctx := context.Background()
			tenant := "tenant-simulation"
			origin := "https://fixture.example.test"
			if pluginID == "example.simulator" {
				origin = genericPluginOrigin
				t.Setenv("NOTIFICATION_INSTALL_SOCKET", "/simulation-snapshot/install.sock")
				entry := genericCatalogEntry{PluginID: pluginID, PluginVersion: "1.0.0"}
				entry.UI.Simulation.ConfigField = "mode"
				entry.UI.Simulation.Equals = json.RawMessage(`"simulate"`)
				genericCatalogCache.Lock()
				genericCatalogCache.socket = genericSocket()
				genericCatalogCache.expires = time.Now().Add(time.Minute)
				genericCatalogCache.entries = []genericCatalogEntry{entry}
				genericCatalogCache.err = nil
				genericCatalogCache.Unlock()
			}
			manifest := contract.PluginManifestV1{APIVersion: "1.0", IdentityFields: []string{"account"}, PluginID: pluginID, PluginVersion: "1.0.0", Name: "Simulation", Channels: []contract.Channel{contract.ChannelEmail}, ContentModes: []string{"text"}, ConfigSchema: json.RawMessage(`{"type":"object","properties":{"account":{"type":"string"},"mode":{"type":"string"}}}`), RecipientSchema: json.RawMessage(`{"type":"object"}`), SecretFields: []string{}}
			plugin, err := store.RegisterPlugin(ctx, tenant, "simulation-plugin", strings.Repeat("a", 64), contract.PluginRegistration{PluginID: pluginID, PluginVersion: "1.0.0", Origin: origin, AuthSecret: "simulation-secret", ManifestDigest: strings.Repeat("b", 64)}, manifest)
			if err != nil {
				t.Fatal(err)
			}
			grantFixturePlugin(t, store, tenant, plugin.ID)
			account, err := store.CreateInstance(ctx, tenant, "simulation-account", strings.Repeat("c", 64), contract.InstanceCreate{PluginRegistrationID: plugin.ID, Name: "Simulator", Channel: contract.ChannelEmail, Config: json.RawMessage(`{"mode":"simulate","account":"fixed"}`), ProviderIdentity: map[string]string{}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			enabled := true
			if _, err = store.UpdateInstance(ctx, tenant, account.ID, "simulation-enable", strings.Repeat("d", 64), contract.InstanceUpdate{ExpectedVersion: 1, Enabled: &enabled}); err != nil {
				t.Fatal(err)
			}
			first, err := store.AcceptSubmission(ctx, tenant, "simulation-submit-one", strings.Repeat("e", 64), fixtureSubmission(account.ID, "one@example.test"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = store.UpdateInstance(ctx, tenant, account.ID, "simulation-real", strings.Repeat("f", 64), contract.InstanceUpdate{ExpectedVersion: 2, ConfigPatch: json.RawMessage(`{"mode":"real"}`)}); err != nil {
				t.Fatal(err)
			}
			second, err := store.AcceptSubmission(ctx, tenant, "simulation-submit-two", strings.Repeat("1", 64), fixtureSubmission(account.ID, "two@example.test"))
			if err != nil {
				t.Fatal(err)
			}
			old, err := store.GetDelivery(ctx, tenant, first.DeliveryIDs[0])
			if err != nil || !old.Simulated || old.ConfigVersion != 2 {
				t.Fatalf("old snapshot %+v %v", old, err)
			}
			current, err := store.GetDelivery(ctx, tenant, second.DeliveryIDs[0])
			if err != nil || current.Simulated || current.ConfigVersion != 3 {
				t.Fatalf("new snapshot %+v %v", current, err)
			}
			page, err := store.ListDeliveries(ctx, tenant, DeliveryFilter{Page: 1, PageSize: 10})
			if err != nil || len(page.Items) != 2 {
				t.Fatalf("simulation list %+v %v", page, err)
			}
			count := 0
			for _, item := range page.Items {
				if item.Simulated {
					count++
				}
			}
			if count != 1 {
				t.Fatal("list lost immutable simulation marker")
			}
		})
	}
}
