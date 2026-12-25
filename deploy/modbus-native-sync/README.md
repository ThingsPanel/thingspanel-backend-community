# Managed Modbus and HTTP providers

Encore owns device activation. This directory publishes immutable provider releases to the connector catalog. Catalog publication, administrative enablement, heartbeat and telemetry do not activate a device.

## Upgrade and operation

1. Stop the old Python projection service and old polling workers before switching traffic. Remove the synchronizer from restart policies and revoke its dedicated database access. The synchronizer image entrypoint and Gin projection write route have been removed. Existing projected rows are not migrated or automatically activated. The authenticated legacy disable endpoint only retires tenant-owned historical projections.
2. Apply the Encore metadata migrations, including `0042_plugin_activation.up.sql`. Configure `TP_SOURCE_DEPLOYMENT_ID` and a private `TP_PLUGIN_RUNTIME_POSTGRES_DSN` with the required runtime and installation access. Route the plugin HTTP calls directly to Encore. Deploy plugin builds that support configuration receipts together with the backend. Keep old workers stopped during rollback until their access and polling behavior have been reviewed.
3. Register the verified releases below. Allow only the selected provider IDs in `TP_MODBUS_TCP_PROVIDER_IDS`, `TP_MODBUS_RTU_PROVIDER_IDS` and `TP_HTTP_PROVIDER_IDS`. Set `TP_MODBUS_PLUGIN_TENANTS` and `TP_HTTP_PLUGIN_TENANTS` to the permitted Community tenant IDs. Use independent managed identities for Modbus and HTTP, separate approved MQTT client IDs and grants scoped to the targets. Use `MODBUS_MQTT_CLIENT_ID` to override the default `modbus-managed`.
4. Authenticate as the owning tenant and send `POST /api/v2/devices/{deviceID}/activations` with an `Idempotency-Key` and the current `{"expectedResourceVersion":1}` value. Request activation for the gateway first, then each bound child. The gateway and child must be enabled, belong to the same tenant and use the same protocol. HTTP devices require an Encore token credential. Keep the token out of the template and device parameters.
5. The managed plugin reads its configuration using Bearer authentication. The gateway response includes `applications` for the gateway and all eligible children. Direct list entries carry `application`. After preparing the configuration, the plugin posts `{"applications":[...]}` to `/api/v1/plugin/device/applied` and requires a matching `data.applications` response. Each record binds `tenantId`, `deviceId`, `eventId`, `generation` and `contentDigest`. Check the operation and the device's activation state separately from its online status.
6. Use `PUT /api/v2/devices/{deviceID}/administrative-state` for administrative disablement. A disabled gateway invalidates the affected child generations. Re-enabling the devices requires fresh activation requests. Modbus rechecks authorization before each poll, checks gateway membership every five seconds and refreshes direct targets every ten seconds. If a check fails, collection must stop. Verify at the device and confirm that an inactive device stays idle after restart.

## Provider releases

For the managed HTTP adapter, set `P_PLATFORM_NATIVE_APPLICATIONS=true`, `P_PLATFORM_MANAGED=true` and a unique, approved `P_PLATFORM_MQTT_CLIENT_ID`. Use `P_PLATFORM_URL` for the private Encore address. Configure `P_PLATFORM_API_TOKEN` and MQTT credentials via private runtime secrets. Enable managed mode in the Modbus configuration and set `MODBUS_THINGSPANEL_ADDRESS` and `MODBUS_THINGSPANEL_TOKEN` for its own installation. Do not share MQTT credentials with HTTP.

The runtime database account reads installation and identity records and creates device ID reservations and configurations. It must be able to read and update its projected devices. PostgreSQL identity triggers use row locks on reservations, and the configuration trigger reads `native_runtime_managed_configurations.device_config_id`. Keep identity issuance, publishing, migrations and user accounts outside this role. Installations and short-lived grants in the validation lab are disposable.

| Protocol | Device kind | Provider ID | Device parameters |
| --- | --- | --- | --- |
| MODBUS_TCP | gateway | `3f41bb79-ca23-52ac-85e7-45c5f0ec3f7c` | `reg_pkg` |
| MODBUS_TCP | subdevice | `d992483c-0bdd-5425-ba0e-c33014c4d3c7` | `{}` |
| MODBUS_TCP | standalone | `cbe20c74-ef5e-5245-81cd-409ad2832c91` | `host`, `port`, `unitId` |
| MODBUS_RTU | gateway | `2c257765-0a99-41f2-9c1d-749bb10bff9f` | `reg_pkg` |
| MODBUS_RTU | subdevice | `3843b3ff-6288-4f96-861a-3e7c29aa1bf8` | `{}` |
| HTTP | standalone | `0f6972b5-54cd-4ef5-b9fa-80d5a077844a` | `{}` |

For Modbus children, set the station address on the gateway membership. Configure `CommandRawList` on child and direct templates. Use activity timeouts of at least 60 seconds or three times the longest poll interval, whichever is longer. Direct polling additionally needs a native tenant UUID in `TP_MODBUS_DIRECT_ALLOWED_TENANTS` and an approved numeric private `host:port` in both Encore's `TP_MODBUS_DIRECT_ALLOWED_TARGETS` and the plugin's `MODBUS_DIRECT_ALLOWED_TARGETS`. Empty lists deny direct connections.

## One-time isolated publication

Build from this directory with `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 python3 build-publisher.py` on a POSIX shell, adjusting the architecture for the target. The executable embeds the manifests. It uses the same schema validation, immutable release store and publication audit as Encore. Existing releases with different content cannot be overwritten.

Use a short-lived login per protocol on the isolated `connector_runtime` database. Grant only database connection, schema usage, `SELECT, INSERT` on `provider_releases` and `INSERT` on `provider_publication_events`. The respective login names must end with `_pub_modbus_tcp`, `_pub_modbus_rtu` and `_pub_http`. Supply each DSN in its own private file. Keep all credentials out of the repository and command line.

Set each version and SHA-256 digest from the verified artifact. Digest values include the `sha256:` prefix. Replace `--dsn-file <path>` with `--validate-only` for a database-free manifest check.

```sh
./sync-linux --publish-once MODBUS_TCP --version "$TCP_VERSION" --digest "$TCP_DIGEST" --dsn-file /run/secrets/tcp-publisher
./sync-linux --publish-once MODBUS_RTU --version "$RTU_VERSION" --digest "$RTU_DIGEST" --dsn-file /run/secrets/rtu-publisher
./sync-linux --publish-once HTTP --version "$HTTP_VERSION" --digest "$HTTP_DIGEST" --dsn-file /run/secrets/http-publisher
```

Use the returned provider ID, full version including the artifact hash, and schema digest when creating each template. Modbus TCP 1.0.1 publishes gateway and child releases only. Version 1.0.2 includes direct devices. The version label alone does not prove that an adapter supports receipts. Revoke each temporary login and remove its private DSN after publishing.

## Existing TCP catalog watcher

Running the executable without arguments preserves the TCP install watcher in `publisher.compose.yml`. Pin `MODBUS_INSTALLED_VERSION` and `MODBUS_INSTALLED_ARTIFACT_DIGEST` to the signed artifact for the deployment architecture. The watcher's restricted database role additionally needs installation status reads. It checks the enabled installation, matching version and plugin health before publishing. Where broker authorization depends on activation, use the isolated one-time publication above to prepare the catalog first.

Set `VITE_MANAGED_MODBUS_IDS` to the watched provider IDs. Expose only the watcher's status directory read-only under the same-origin installed-protocols route. The atomic `modbus.json` contains `enabled`, `checkedAt`, `pluginVersion`, `version`, `capabilities` and `providerIds`. One-time publication does not create this status file.
