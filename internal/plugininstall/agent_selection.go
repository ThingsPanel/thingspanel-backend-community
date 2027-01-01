package plugininstall

// Negotiated exact selection RPCs. This deliberately remains separate from
// the legacy Agent interface and wire structs. The asynchronous engine cannot
// safely use explicit selections until it persists immutable per-generation
// proof and implements the selected-reservation transition contract.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
)

const SignedEntrySelectionCapability = "signed-entry-selection-v1"

var (
	ErrAgentSelectionUnsupported = errors.New("host agent does not support exact signed connector selection")
	ErrAgentSelectionMismatch    = errors.New("exact signed connector selection does not match agent catalog or receipt")
	selectionHex                 = regexp.MustCompile("^[0-9a-f]{64}$")
	selectionTag                 = regexp.MustCompile("^plugin-connectors-v[0-9]+\\.[0-9]+\\.[0-9]+$")
	selectionID                  = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,62}$")
)

// SignedEntryProof is the Agent's negotiated public immutable proof. No secret
// belongs here. Durable storage and selected generation lifecycle are future
// coordinated work; a version label is not a substitute for this proof.
type SignedEntryProof struct {
	CatalogSHA256     string `json:"catalog_sha256"`
	EntrySHA256       string `json:"entry_sha256"`
	ReleaseTag        string `json:"release_tag"`
	PluginID          string `json:"plugin_id"`
	Version           string `json:"version"`
	ArchiveSHA256     string `json:"image_archive_sha256"`
	ArchiveSize       int64  `json:"image_archive_size"`
	ImageID           string `json:"image_id"`
	ImagePlatform     string `json:"image_platform"`
	ImageStore        string `json:"image_store"`
	ServiceIdentifier string `json:"service_identifier"`
}

func selectionText(s string, max int) bool {
	return len(s) > 0 && len(s) <= max && !strings.ContainsAny(s, "\x00\r\n")
}
func (p SignedEntryProof) valid() bool {
	return selectionHex.MatchString(p.CatalogSHA256) && selectionHex.MatchString(p.EntrySHA256) &&
		selectionText(p.ReleaseTag, 128) && selectionTag.MatchString(p.ReleaseTag) && selectionID.MatchString(p.PluginID) &&
		selectionText(p.Version, 64) && selectionHex.MatchString(p.ArchiveSHA256) && p.ArchiveSize > 0 && p.ArchiveSize <= 512<<20 &&
		strings.HasPrefix(p.ImageID, "sha256:") && selectionHex.MatchString(strings.TrimPrefix(p.ImageID, "sha256:")) &&
		(p.ImagePlatform == "linux/amd64" || p.ImagePlatform == "linux/arm64") && (p.ImageStore == "classic" || p.ImageStore == "containerd") &&
		selectionText(p.ServiceIdentifier, 128)
}

type SelectedCatalogEntry struct {
	Entry CatalogEntry     `json:"entry"`
	Proof SignedEntryProof `json:"proof"`
}

func (s SelectedCatalogEntry) valid() bool {
	return s.Proof.valid() && s.Entry.ID == s.Proof.PluginID && s.Entry.Version == s.Proof.Version && s.Entry.ServiceIdentifier == s.Proof.ServiceIdentifier
}

// ExactSelectionAgent is optional; detecting it is not evidence of a remote
// capability. The new endpoint must actually return the negotiated capability.
type ExactSelectionAgent interface {
	CatalogSelections(context.Context) ([]SelectedCatalogEntry, error)
	PrepareSelected(context.Context, PrepareRequest, SignedEntryProof) (SelectedPrepareReceipt, error)
}

type SelectedPreparation struct {
	State         string `json:"state"`
	Active        bool   `json:"active"`
	Instance      string `json:"instance"`
	Generation    uint64 `json:"generation"`
	RequestKey    string `json:"request_key"`
	PayloadHash   string `json:"payload_hash,omitempty"`
	ImageID       string `json:"image_id,omitempty"`
	ContainerName string `json:"container_name,omitempty"`
	ContainerID   string `json:"container_id,omitempty"`
	ErrorCode     string `json:"error_code,omitempty"`
}
type SelectedActivation struct {
	Instance      string `json:"instance"`
	Generation    uint64 `json:"generation"`
	RequestKey    string `json:"request_key"`
	ContainerName string `json:"container_name"`
	ContainerID   string `json:"container_id"`
	GrantID       string `json:"grant_id"`
	LeaseExpires  int64  `json:"lease_expires_unix"`
	Revoked       bool   `json:"revoked"`
	RevokeReason  string `json:"revoke_reason,omitempty"`
	StartIntent   bool   `json:"start_intent"`
	Started       bool   `json:"started"`
	StopIntent    bool   `json:"stop_intent"`
}
type SelectedPrepareReceipt struct {
	Proof       SignedEntryProof
	Preparation *SelectedPreparation
	Activation  *SelectedActivation // distinct already-started receipt, not a newly prepared container
}

type selectedWireRequest struct {
	Capability        string            `json:"capability"`
	Instance          string            `json:"instance"`
	Generation        uint64            `json:"generation"`
	RequestKey        string            `json:"request_key"`
	Profile           string            `json:"profile"`
	Values            map[string]string `json:"values"`
	IdentityToken     string            `json:"identity_token"`
	ServiceIdentifier string            `json:"service_identifier"`
	Selection         SignedEntryProof  `json:"selection"`
}
type selectedWireResponse struct {
	OK          bool                   `json:"ok"`
	Error       string                 `json:"error,omitempty"`
	Capability  string                 `json:"capability,omitempty"`
	Selections  []SelectedCatalogEntry `json:"selections,omitempty"`
	Selection   *SignedEntryProof      `json:"selection,omitempty"`
	Preparation *SelectedPreparation   `json:"preparation,omitempty"`
	Activation  *SelectedActivation    `json:"activation,omitempty"`
}

// Check JSON shape, duplicate keys (including case aliases), depth and
// trailing bytes before the strict decoder. The selected capability version
// has an exact wire contract; malformed success is never legacy fallback.
func uniqueSelectionJSON(raw []byte) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	var value func(int) error
	value = func(depth int) error {
		if depth > 64 {
			return ErrAgentSelectionMismatch
		}
		t, err := d.Token()
		if err != nil {
			return err
		}
		switch t {
		case json.Delim('{'):
			seen := map[string]bool{}
			for d.More() {
				k, err := d.Token()
				if err != nil {
					return err
				}
				key, ok := k.(string)
				if !ok {
					return ErrAgentSelectionMismatch
				}
				// JSON case aliases are ambiguous to Go's field matcher. Exact
				// catalog field names are case-sensitive; reject ambiguous keys.
				key = strings.ToLower(key)
				if seen[key] {
					return ErrAgentSelectionMismatch
				}
				seen[key] = true
				if err := value(depth + 1); err != nil {
					return err
				}
			}
			end, err := d.Token()
			if err != nil || end != json.Delim('}') {
				return ErrAgentSelectionMismatch
			}
		case json.Delim('['):
			for d.More() {
				if err := value(depth + 1); err != nil {
					return err
				}
			}
			end, err := d.Token()
			if err != nil || end != json.Delim(']') {
				return ErrAgentSelectionMismatch
			}
		case json.Delim('}'), json.Delim(']'):
			return ErrAgentSelectionMismatch
		}
		return nil
	}
	if err := value(0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return ErrAgentSelectionMismatch
	}
	return nil
}

// The selected protocol has exact case-sensitive field names. Go's default
// decoder otherwise accepts aliases even without duplicate keys.
func exactSelectionShape(raw []byte) bool {
	var doc map[string]json.RawMessage
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	allowed := map[string]bool{"ok": true, "error": true, "capability": true, "selections": true, "selection": true, "preparation": true, "activation": true}
	for k := range doc {
		if !allowed[k] {
			return false
		}
	}
	proof := func(raw json.RawMessage) bool {
		var q map[string]json.RawMessage
		if json.Unmarshal(raw, &q) != nil {
			return false
		}
		fields := map[string]bool{"catalog_sha256": true, "entry_sha256": true, "release_tag": true, "plugin_id": true, "version": true, "image_archive_sha256": true, "image_archive_size": true, "image_id": true, "image_platform": true, "image_store": true, "service_identifier": true}
		if len(q) != len(fields) {
			return false
		}
		for k := range q {
			if !fields[k] {
				return false
			}
		}
		return true
	}
	if q, ok := doc["selection"]; ok && !proof(q) {
		return false
	}
	if q, ok := doc["selections"]; ok {
		var rows []map[string]json.RawMessage
		if json.Unmarshal(q, &rows) != nil || rows == nil {
			return false
		}
		for _, r := range rows {
			if len(r) != 2 || r["entry"] == nil || !proof(r["proof"]) {
				return false
			}
		}
	}
	return true
}

func (a *UnixAgent) selectionCall(ctx context.Context, path string, in any) (selectedWireResponse, error) {
	var out selectedWireResponse
	if path != "/v1/catalog-selection" && path != "/v1/prepare-selected" {
		return out, ErrAgentRejected
	}
	token, err := a.tokenFile()
	if err != nil {
		return out, ErrAgentOffline
	}
	body, err := json.Marshal(in)
	if err != nil || len(body) > 64*1024 {
		return out, ErrInvalidConfig
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://agent"+path, bytes.NewReader(body))
	if err != nil {
		return out, ErrAgentRejected
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := a.http.Do(req)
	if err != nil {
		return out, ErrAgentOffline
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed:
		return out, ErrAgentSelectionUnsupported
	case res.StatusCode == http.StatusConflict:
		return out, ErrAgentConflict
	case res.StatusCode >= 500:
		return out, ErrAgentOffline
	case res.StatusCode != http.StatusOK:
		return out, ErrAgentRejected
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 || uniqueSelectionJSON(raw) != nil || !exactSelectionShape(raw) {
		return out, ErrAgentSelectionMismatch
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&out) != nil || !out.OK || out.Capability != SignedEntrySelectionCapability || out.Error != "" {
		return selectedWireResponse{}, ErrAgentSelectionMismatch
	}
	return out, nil
}

func (a *UnixAgent) CatalogSelections(ctx context.Context) ([]SelectedCatalogEntry, error) {
	out, err := a.selectionCall(ctx, "/v1/catalog-selection", struct{}{})
	if err != nil {
		return nil, err
	}
	if out.Selection != nil || out.Preparation != nil || out.Activation != nil {
		return nil, ErrAgentSelectionMismatch
	}
	seen := map[string]bool{}
	for _, s := range out.Selections {
		if !s.valid() || seen[s.Entry.ID] {
			return nil, ErrAgentSelectionMismatch
		}
		seen[s.Entry.ID] = true
	}
	return out.Selections, nil
}

// PreflightSelectedCatalog is a read-only capability/selection check. Call it
// before any configuration secret write, generation increment or identity
// revoke. It intentionally cannot replace an atomic Agent reservation, because
// the current signed catalog may change after this call.
func PreflightSelectedCatalog(ctx context.Context, a Agent, p SignedEntryProof) (CatalogEntry, error) {
	if !p.valid() {
		return CatalogEntry{}, ErrAgentSelectionMismatch
	}
	selected, ok := a.(ExactSelectionAgent)
	if !ok {
		return CatalogEntry{}, ErrAgentSelectionUnsupported
	}
	rows, err := selected.CatalogSelections(ctx)
	if err != nil {
		return CatalogEntry{}, err
	}
	seen := map[string]bool{}
	var match *CatalogEntry
	for _, r := range rows {
		if !r.valid() || seen[r.Entry.ID] {
			return CatalogEntry{}, ErrAgentSelectionMismatch
		}
		seen[r.Entry.ID] = true
		if r.Proof == p {
			e := r.Entry
			match = &e
		}
	}
	if match == nil {
		return CatalogEntry{}, ErrAgentSelectionMismatch
	}
	return *match, nil
}

func (a *UnixAgent) PrepareSelected(ctx context.Context, r PrepareRequest, p SignedEntryProof) (SelectedPrepareReceipt, error) {
	if !p.valid() || r.Instance != p.PluginID || r.Plugin != p.PluginID || r.ServiceIdentifier != p.ServiceIdentifier ||
		r.Generation == 0 || !selectionText(r.RequestKey, 128) || !selectionText(r.IdentityToken, 8192) {
		return SelectedPrepareReceipt{}, ErrInvalidConfig
	}
	out, err := a.selectionCall(ctx, "/v1/prepare-selected", selectedWireRequest{SignedEntrySelectionCapability, r.Instance, r.Generation, r.RequestKey, r.Plugin, r.Values, r.IdentityToken, r.ServiceIdentifier, p})
	if err != nil {
		return SelectedPrepareReceipt{}, err
	}
	if out.Selection == nil || *out.Selection != p || len(out.Selections) != 0 || (out.Preparation == nil) == (out.Activation == nil) {
		return SelectedPrepareReceipt{}, ErrAgentSelectionMismatch
	}
	if q := out.Preparation; q != nil {
		if q.Instance != r.Instance || q.Generation != r.Generation || q.RequestKey != r.RequestKey || q.ImageID != p.ImageID || q.State != "prepared" || q.Active || q.ErrorCode != "" ||
			!strings.HasPrefix(q.PayloadHash, "sha256:") || !selectionHex.MatchString(strings.TrimPrefix(q.PayloadHash, "sha256:")) || !selectionHex.MatchString(q.ContainerID) || q.ContainerName == "" {
			return SelectedPrepareReceipt{}, ErrAgentSelectionMismatch
		}
	} else if q := out.Activation; q.Instance != r.Instance || q.Generation != r.Generation || q.RequestKey != r.RequestKey || !q.Started || q.Revoked || q.StopIntent || q.LeaseExpires <= 0 || !selectionHex.MatchString(q.ContainerID) || q.ContainerName == "" {
		return SelectedPrepareReceipt{}, ErrAgentSelectionMismatch
	}
	return SelectedPrepareReceipt{p, out.Preparation, out.Activation}, nil
}

// ResolveCurrentCatalog keeps existing unversioned callers on the original
// current catalog. It never advertises an exact proof by guessing. Explicit
// selection invokes the negotiated preflight and can never fall back.
func ResolveCurrentCatalog(ctx context.Context, a Agent, id string, explicit *SignedEntryProof) (CatalogEntry, error) {
	if explicit != nil {
		if id != explicit.PluginID {
			return CatalogEntry{}, ErrAgentSelectionMismatch
		}
		return PreflightSelectedCatalog(ctx, a, *explicit)
	}
	rows, err := a.Catalog(ctx)
	if err != nil {
		return CatalogEntry{}, ErrAgentDown
	}
	for _, row := range rows {
		if row.ID == id {
			return row, nil
		}
	}
	return CatalogEntry{}, ErrUnknownPlugin
}

// Compile-time capability check, no changes to the legacy Agent interface.
var _ ExactSelectionAgent = (*UnixAgent)(nil)
