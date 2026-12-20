package notification

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"encore.app/l1-access/authn"
	"encore.app/l3-core/notification/contract"
)

var releaseMu sync.Mutex

type installSelection struct {
	ID      string `json:"pluginId"`
	Version string `json:"pluginVersion"`
}

// Only a release identifier crosses the boundary. Executable paths, secrets
// and service addresses can never be selected by the browser.
func validInstallSelection(s installSelection) bool {
	return genericSelection(s) || s == (installSelection{"thingspanel.wecom", "1.0.0"}) || s == (installSelection{"thingspanel.aliyunvoice", "1.0.0"}) || s == (installSelection{"thingspanel.dingtalk", "1.0.1"}) || s == (installSelection{"thingspanel.aliyunsms", "1.0.2"})
}

func validRemoval(s installSelection) bool {
	return validInstallSelection(s) || s == (installSelection{"thingspanel.aliyunsms", "1.0.1"})
}

func installerSocket(selection installSelection) string {
	if genericSelection(selection) {
		return genericSocket()
	}
	socket := os.Getenv("NOTIFICATION_INSTALL_SOCKET")
	if socket != "" && selection.ID == "thingspanel.wecom" {
		return filepath.Join(filepath.Dir(socket), "wecom.sock")
	}
	if socket != "" && selection.ID == "thingspanel.aliyunvoice" {
		return filepath.Join(filepath.Dir(socket), "aliyunvoice.sock")
	}
	if socket != "" && selection.ID == "thingspanel.aliyunsms" {
		return filepath.Join(filepath.Dir(socket), "aliyunsms.sock")
	}
	return socket
}

func activateLocalPlugin(ctx context.Context, selection installSelection) (contract.PluginRegistration, error) {
	return callInstaller(ctx, selection, "/install")
}
func callInstaller(ctx context.Context, selection installSelection, action string) (contract.PluginRegistration, error) {
	var empty contract.PluginRegistration
	socket := installerSocket(selection)
	if socket == "" {
		return empty, ErrManagementUnavailable
	}
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	body, _ := json.Marshal(selection)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+action, bytes.NewReader(body))
	if err != nil {
		return empty, ErrManagementUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Transport: transport, Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return empty, ErrManagementUnavailable
	}
	defer res.Body.Close()
	if action == "/uninstall" {
		if res.StatusCode != 204 {
			return empty, ErrManagementUnavailable
		}
		return empty, nil
	}
	var reply struct {
		Origin string `json:"origin"`
		Token  string `json:"token"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 16384)).Decode(&reply) != nil || !validPluginOriginShape(reply.Origin) || reply.Token == "" {
		return empty, ErrManagementUnavailable
	}
	return contract.PluginRegistration{PluginID: selection.ID, PluginVersion: selection.Version, Origin: reply.Origin, AuthSecret: reply.Token}, nil
}

func (h *ManagementHTTPHandler) installNotificationPlugin(w http.ResponseWriter, r *http.Request, data *authn.Data, bearer string) {
	var selection installSelection
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	key := r.Header.Get("Idempotency-Key")
	sum := sha256.Sum256(append([]byte("install-v1:"), raw...))
	digest := hex.EncodeToString(sum[:])
	if err != nil || contract.DecodeStrictJSON(raw, &selection) != nil || !validInstallSelection(selection) || !validManagementRequest(key, digest) {
		writeManagementError(w, r, 400, ErrManagementInvalid)
		return
	}
	if h.service.platformPlugins == nil || h.service.pluginHTTP == nil || h.service.privacy == nil || h.service.privacy.Check() != nil {
		writeManagementError(w, r, 503, ErrManagementUnavailable)
		return
	}
	releaseMu.Lock()
	defer releaseMu.Unlock()
	ctx := r.Context()
	if genericSelection(selection) {
		store, ok := h.service.platformPlugins.(*Store)
		if !ok {
			writeManagementError(w, r, 503, ErrManagementUnavailable)
			return
		}
		unlock, err := store.lockGenericRelease(ctx, selection.ID)
		if err != nil {
			writeManagementError(w, r, 503, ErrManagementUnavailable)
			return
		}
		defer unlock()
	}

	// An old install retry must not restart a release archived since that request.
	actor := platformActorScope(UserPrincipal{UserID: data.UserID, Roles: data.Roles})
	if _, _, replayErr := h.service.platformPlugins.FindPlatformPluginRegistrationReplay(ctx, actor, key, digest); replayErr != nil {
		err := mapManagementError(replayErr)
		if err == ErrManagementNotFound {
			err = ErrManagementConflict
		}
		writeManagementError(w, r, managementStatus(err), err)
		return
	}
	// Check ownership before the installer can mutate an existing release.
	itemsBefore, listErr := h.service.platformPlugins.ListPlatformPlugins(ctx)
	if listErr != nil {
		writeManagementError(w, r, 503, ErrManagementUnavailable)
		return
	}
	for _, existing := range itemsBefore {
		if existing.PluginID == selection.ID && genericSelection(selection) && existing.PluginVersion != selection.Version {
			store, ok := h.service.platformPlugins.(*Store)
			if !ok {
				writeManagementError(w, r, 503, ErrManagementUnavailable)
				return
			}
			pending, err := store.genericReleasePending(ctx, existing.ID)
			if err != nil {
				writeManagementError(w, r, 503, ErrManagementUnavailable)
				return
			}
			if pending {
				writeManagementError(w, r, 409, ErrManagementConflict)
				return
			}
		}
		if existing.PluginID == selection.ID && !validInstalledOrigin(selection, existing.Origin) {
			writeManagementError(w, r, 409, ErrManagementConflict)
			return
		}
	}
	var catalogEntry genericCatalogEntry
	if genericSelection(selection) {
		catalogEntry, err = selectedGenericEntry(ctx, selection)
		if err != nil {
			writeManagementError(w, r, 503, ErrManagementUnavailable)
			return
		}
	}
	request, err := activateLocalPlugin(ctx, selection)
	if err != nil {
		writeManagementError(w, r, 503, err)
		return
	}
	committed := false
	if genericSelection(selection) {
		defer func() {
			if committed {
				return
			}
			restoreCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			for _, prior := range itemsBefore {
				if prior.PluginID == selection.ID {
					_, _ = callInstaller(restoreCtx, installSelection{selection.ID, prior.PluginVersion}, "/install")
					return
				}
			}
			_, _ = callInstaller(restoreCtx, selection, "/uninstall")
		}()
	}
	manifestRaw, manifest, err := h.service.pluginHTTP.FetchManifest(ctx, request.Origin, request.AuthSecret)
	if err != nil || manifest.PluginID != selection.ID || manifest.PluginVersion != selection.Version || validatePluginManifest(manifest) != nil {
		writeManagementError(w, r, 422, ErrPluginManifest)
		return
	}
	request.ManifestDigest = pluginManifestDigest(manifestRaw)
	if genericSelection(selection) && (!validGenericOrigin(request.Origin) || strings.TrimPrefix(pluginManifestDigest(bytes.TrimSpace(manifestRaw)), "sha256:") != catalogEntry.ManifestSHA256) {
		writeManagementError(w, r, 422, ErrPluginManifest)
		return
	}
	items, err := h.service.platformPlugins.ListPlatformPlugins(ctx)
	if err != nil {
		writeManagementError(w, r, 503, ErrManagementUnavailable)
		return
	}
	result := map[string]string{"pluginId": selection.ID, "pluginVersion": selection.Version, "status": "registered"}
	for _, p := range items {
		if p.PluginID != selection.ID {
			continue
		}
		store, ok := h.service.platformPlugins.(interface {
			platformHealthRuntime(context.Context, string) (PluginRuntime, error)
		})
		if !ok {
			writeManagementError(w, r, 503, ErrManagementUnavailable)
			return
		}
		current, err := store.platformHealthRuntime(ctx, p.ID)
		if err != nil {
			writeManagementError(w, r, 503, ErrManagementUnavailable)
			return
		}
		if ((selection.ID == "thingspanel.aliyunsms" && p.PluginVersion == "1.0.1") || (validGenericOrigin(request.Origin) && p.PluginVersion != selection.Version)) && p.Origin == request.Origin && validInstalledOrigin(selection, request.Origin) && subtle.ConstantTimeCompare([]byte(current.AuthSecret), []byte(request.AuthSecret)) == 1 {
			s, ok := h.service.platformPlugins.(*Store)
			if !ok || s.upgradeAliyun(ctx, p.ID, request, manifest) != nil {
				writeManagementError(w, r, 503, ErrManagementUnavailable)
				return
			}
			committed = true
			writeManagementSuccess(w, r, 200, result)
			return
		}
		if subtle.ConstantTimeCompare([]byte(current.AuthSecret), []byte(request.AuthSecret)) != 1 || p.PluginVersion != selection.Version || p.Origin != request.Origin || p.ManifestDigest != request.ManifestDigest {
			writeManagementError(w, r, 409, ErrManagementInvalid)
			return
		}
		committed = true
		writeManagementSuccess(w, r, 200, result)
		return
	}
	_, err = h.service.RegisterPlugin(ctx, data, bearer, key, digest, request)
	if err != nil {
		writeManagementError(w, r, managementStatus(err), err)
		return
	}
	committed = true
	writeManagementSuccess(w, r, 200, result)
}

// The installer preserves the service token. Keep the registration and its
// encryption AAD, account references and grant history across the upgrade.
func (s *Store) upgradeAliyun(ctx context.Context, id string, request contract.PluginRegistration, manifest contract.PluginManifestV1) error {
	db, err := s.database()
	if err != nil {
		return err
	}
	if validGenericOrigin(request.Origin) {
		var pending bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM notification_deliveries d JOIN notification_instance_configs c ON (c.tenant_id,c.instance_id,c.config_version)=(d.tenant_id,d.instance_id,d.config_version) WHERE c.plugin_registration_id=$1 AND ((d.dispatch_status='accepted' AND d.delivery_status='pending') OR d.dispatch_status IN ('sending','queued')))`, id).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return ErrManagementConflict
		}
		var oldRaw []byte
		if err := db.QueryRowContext(ctx, `SELECT manifest FROM notification_plugin_registrations WHERE id=$1 AND archived_at IS NULL`, id).Scan(&oldRaw); err != nil {
			return err
		}
		var old contract.PluginManifestV1
		if json.Unmarshal(oldRaw, &old) != nil {
			return ErrPluginManifest
		}
		// Existing account versions must remain readable across both upgrade and rollback.
		old.PluginVersion = manifest.PluginVersion
		old.Name = manifest.Name
		a, _ := json.Marshal(old)
		b, _ := json.Marshal(manifest)
		if !equalManifestJSON(a, b) {
			return ErrPluginManifest
		}
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	var updated string
	return db.QueryRowContext(ctx, `WITH upgraded AS (
 UPDATE notification_plugin_registrations SET plugin_version=$5,manifest=$2,manifest_digest=$3,version=version+1,health='unknown'
 WHERE id=$1 AND archived_at IS NULL AND plugin_id=$6 AND origin=$4
 RETURNING id,version,enabled,health)
 INSERT INTO notification_plugin_registration_states(registration_id,version,enabled,health)
 SELECT id,version,enabled,health FROM upgraded RETURNING registration_id`, id, string(raw), strings.TrimPrefix(request.ManifestDigest, "sha256:"), request.Origin, request.PluginVersion, request.PluginID).Scan(&updated)
}

func (s *Store) genericReleasePending(ctx context.Context, id string) (bool, error) {
	db, err := s.database()
	if err != nil {
		return false, err
	}
	var pending bool
	err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM notification_deliveries d JOIN notification_instance_configs c ON (c.tenant_id,c.instance_id,c.config_version)=(d.tenant_id,d.instance_id,d.config_version) WHERE c.plugin_registration_id=$1 AND ((d.dispatch_status='accepted' AND d.delivery_status='pending') OR d.dispatch_status IN ('sending','queued')))`, id).Scan(&pending)
	return pending, err
}

// A database session lock spans external activation and the registration commit.
// Submission and claim transactions take the shared side, across Core replicas.
func (s *Store) lockGenericRelease(ctx context.Context, pluginID string) (func(), error) {
	db, err := s.database()
	if err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err = conn.ExecContext(ctx, `SELECT pg_advisory_lock(hashtextextended($1,742190643))`, pluginID); err != nil {
		conn.Close()
		return nil, err
	}
	return func() {
		_, _ = conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock(hashtextextended($1,742190643))`, pluginID)
		_ = conn.Close()
	}, nil
}

// JSONB normalizes object ordering. Decode numbers without float conversion so
// large integer bounds cannot become accidentally equal through rounding.
func equalManifestJSON(a, b []byte) bool {
	decode := func(raw []byte) (any, error) {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var value any
		err := decoder.Decode(&value)
		return value, err
	}
	av, ae := decode(a)
	bv, be := decode(b)
	return ae == nil && be == nil && reflect.DeepEqual(av, bv)
}
