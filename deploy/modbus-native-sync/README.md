# Native Modbus runtime projection

`projection.py` bridges native device metadata to the managed Modbus runtime using deployment-authenticated, tenant-scoped Community endpoints. It never publishes telemetry. The installed plugin performs all reads.

Required environment variables are `MODBUS_METADATA_DATABASE_URL`, `TP_AUTOMATION_TOKEN`, `TP_DEPLOYMENT_ID`, and `TRUSTED_PROVIDER_IDS` (comma-separated immutable catalog provider UUIDs). Optional `MODBUS_BACKEND_URL` and `MODBUS_PLUGIN_URL` default to Compose aliases. Keep credentials in private deployment secrets.

The Community backend and plugin must both set an explicit direct-target allowlist. `TP_MODBUS_DIRECT_ALLOWED_TARGETS` on Community and `MODBUS_DIRECT_ALLOWED_TARGETS` on the plugin contain comma-separated numeric `host:port` values approved by operations. Empty lists deny direct connections. Restrict the service identity and metadata DB account to this deployment.

Native standalone device parameters are `host`, `port`, `unitId`. Gateway credentials use `reg_pkg`. Subdevices use the tenant-owned gateway relationship and station address. Templates retain `CommandRawList`. Activity policy should be used for direct and child devices, with at least 60 seconds or three times the longest poll interval.

Disabling or deleting a native device or template disables its runtime projection and requests a gateway disconnect where applicable. The plugin refreshes its active direct-device list, cancels removed polling tasks, and does not receive disabled devices. Configuration changes refresh only affected devices.

## Provider registration

Build the catalog publisher with `GOOS=linux GOARCH=arm64 python3 build-publisher.py` for an arm64 deployment. The build uses the repository's authoritative catalog validation, immutable release store and audit implementation. `publisher.go.template` is a standalone deployment entrypoint, not an Encore API. Use the restricted publisher DB role and a private password file. The role needs only installation status reads and catalog publication/audit privileges, not device mutations.

Pin `MODBUS_INSTALLED_VERSION` and `MODBUS_INSTALLED_ARTIFACT_DIGEST` to the verified installation artifact. The watcher requires enabled installation state, matching version and healthy original plugin before registering manifests. Existing immutable releases are never overwritten. Status keeps `enabled` and `checkedAt`, with `version`, `capabilities` and `providerIds` for capability-aware template selection.

Approve native tenant UUIDs separately with `TP_MODBUS_DIRECT_ALLOWED_TENANTS` on Community. Both tenant and target must be allowed. The polling plugin must receive the corresponding target allowlist. Removing either approval suppresses direct-device configuration reads. A rejected projection update disables the previous runtime projection, so its old destination cannot keep collecting.

For the frontend, set `VITE_MANAGED_MODBUS_IDS` to the deployed catalog provider IDs and expose the watcher's status directory read-only through the same-origin installed-protocols route. The watcher writes `modbus.json` atomically. Mount only that directory in the frontend container, not the publisher password. Keep this configuration local to the intended deployment.

Before starting the watcher, obtain the image ID (including its sha256 prefix) from the verified signed catalog for the deployed architecture. Use the same image and plugin version in the Agent and watcher. The watcher substitutes both pins into the schema templates before validation. The public status file carries the plugin version in `pluginVersion` and the exact provider version used by the template editor in `version`. The latter includes image digest build metadata so candidates and official builds can coexist without mutating a provider release or invalidating existing templates.
