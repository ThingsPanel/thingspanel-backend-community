package plugininstall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

type selectionTransport func(*http.Request) (*http.Response, error)

func (f selectionTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func selectionResponse(code int, body []byte) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(body))}
}
func selectionJSON(v any) []byte { b, _ := json.Marshal(v); return b }
func proofFixture() SignedEntryProof {
	return SignedEntryProof{
		CatalogSHA256: strings.Repeat("a", 64), EntrySHA256: strings.Repeat("b", 64), ReleaseTag: "plugin-connectors-v1.0.17",
		PluginID: "sunspec", Version: "1.0.0", ArchiveSHA256: strings.Repeat("c", 64), ArchiveSize: 3389440, ImageID: "sha256:" + strings.Repeat("d", 64),
		ImagePlatform: "linux/amd64", ImageStore: "classic", ServiceIdentifier: "sunspec",
	}
}
func selectionEntry(p SignedEntryProof) SelectedCatalogEntry {
	return SelectedCatalogEntry{Entry: CatalogEntry{ID: p.PluginID, Version: p.Version, ServiceIdentifier: p.ServiceIdentifier, EnvUser: map[string]FieldSpec{}}, Proof: p}
}
func selectionAgent(f selectionTransport) *UnixAgent {
	return &UnixAgent{http: &http.Client{Transport: f}, tokenFile: func() (string, error) { return "fixture-private-agent-token", nil }}
}
func selectedPrepareFixture() PrepareRequest {
	return PrepareRequest{Instance: "sunspec", Generation: 7, RequestKey: "install-7", Plugin: "sunspec", Values: map[string]string{"SITE": "value"}, IdentityToken: "fixture-runtime-token", ServiceIdentifier: "sunspec"}
}
func preparedResponse(p SignedEntryProof, r PrepareRequest) selectedWireResponse {
	return selectedWireResponse{OK: true, Capability: SignedEntrySelectionCapability, Selection: &p, Preparation: &SelectedPreparation{
		State: "prepared", Instance: r.Instance, Generation: r.Generation, RequestKey: r.RequestKey, ImageID: p.ImageID,
		PayloadHash: "sha256:" + strings.Repeat("e", 64), ContainerID: strings.Repeat("f", 64), ContainerName: "tp-agent-prepared-fixture",
	}}
}

func TestSelectedAgentCapabilityPreflightAndExactPrepareWire(t *testing.T) {
	ctx := context.Background()
	p := proofFixture()
	r := selectedPrepareFixture()
	var calls []string
	a := selectionAgent(func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.URL.Path)
		if req.Method != "POST" || req.URL.Host != "agent" || req.Header.Get("Authorization") != "Bearer fixture-private-agent-token" {
			t.Fatal("bad private RPC")
		}
		b, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		switch req.URL.Path {
		case "/v1/catalog-selection":
			if string(b) != "{}" {
				t.Fatal("preflight contained mutation input")
			}
			return selectionResponse(200, selectionJSON(selectedWireResponse{OK: true, Capability: SignedEntrySelectionCapability, Selections: []SelectedCatalogEntry{selectionEntry(p)}})), nil
		case "/v1/prepare-selected":
			var got selectedWireRequest
			if json.Unmarshal(b, &got) != nil || got.Capability != SignedEntrySelectionCapability || got.Selection != p || got.Instance != r.Instance || got.Generation != r.Generation || got.RequestKey != r.RequestKey || got.Profile != r.Plugin || got.ServiceIdentifier != r.ServiceIdentifier || got.IdentityToken != r.IdentityToken || !reflect.DeepEqual(got.Values, r.Values) {
				t.Fatal("changed selected request")
			}
			return selectionResponse(200, selectionJSON(preparedResponse(p, r))), nil
		default:
			t.Fatal("unexpected fallback/mutation RPC")
			return nil, nil
		}
	})
	entry, err := ResolveCurrentCatalog(ctx, a, p.PluginID, &p)
	if err != nil || entry.ID != p.PluginID || entry.Version != p.Version {
		t.Fatalf("read-only exact preflight %v", err)
	}
	receipt, err := a.PrepareSelected(ctx, r, p)
	if err != nil || receipt.Proof != p || receipt.Preparation == nil || receipt.Activation != nil {
		t.Fatalf("selected receipt %v %+v", err, receipt)
	}
	if !reflect.DeepEqual(calls, []string{"/v1/catalog-selection", "/v1/prepare-selected"}) {
		t.Fatalf("unexpected RPCs %v", calls)
	}
}

func TestSelectedAgentOldAgentUnsupportedNeverFallbackExplicit(t *testing.T) {
	ctx := context.Background()
	p := proofFixture()
	for _, status := range []int{404, 405} {
		var calls []string
		a := selectionAgent(func(req *http.Request) (*http.Response, error) {
			calls = append(calls, req.URL.Path)
			switch req.URL.Path {
			case "/v1/catalog-selection", "/v1/prepare-selected":
				return selectionResponse(status, []byte("old agent")), nil
			case "/v1/catalog":
				return selectionResponse(200, selectionJSON(wireResponse{OK: true, Catalog: []CatalogEntry{selectionEntry(p).Entry}})), nil
			default:
				t.Fatal("unexpected RPC")
				return nil, nil
			}
		})
		if _, err := ResolveCurrentCatalog(ctx, a, p.PluginID, &p); !errors.Is(err, ErrAgentSelectionUnsupported) {
			t.Fatalf("explicit selected old agent %v", err)
		}
		if _, err := a.PrepareSelected(ctx, selectedPrepareFixture(), p); !errors.Is(err, ErrAgentSelectionUnsupported) {
			t.Fatalf("selected prepare old agent %v", err)
		}
		if !reflect.DeepEqual(calls, []string{"/v1/catalog-selection", "/v1/prepare-selected"}) {
			t.Fatalf("fallback happened %v", calls)
		}
		if row, err := ResolveCurrentCatalog(ctx, a, p.PluginID, nil); err != nil || row.Version != p.Version {
			t.Fatalf("ordinary legacy current lookup %v", err)
		}
		if calls[len(calls)-1] != "/v1/catalog" {
			t.Fatal("legacy path changed")
		}
	}
	// In-process old Agent implementation does not implement optional interface.
	if _, err := PreflightSelectedCatalog(ctx, newFakeAgent(), p); !errors.Is(err, ErrAgentSelectionUnsupported) {
		t.Fatalf("old interface %v", err)
	}
}

func TestSelectedPreflightMalformedOrMismatchDoesNotFallback(t *testing.T) {
	ctx := context.Background()
	p := proofFixture()
	base := selectionEntry(p)
	changed := base
	changed.Proof.CatalogSHA256 = strings.Repeat("1", 64)
	changed.Proof.ImageID = "sha256:" + strings.Repeat("2", 64)
	wrongEntry := base
	wrongEntry.Entry.Version = "2.0.0"
	for _, tc := range []struct {
		name   string
		status int
		body   []byte
		want   error
	}{
		{"unauthorized", 401, []byte("sensitive daemon message"), ErrAgentRejected},
		{"forbidden", 403, []byte("sensitive daemon message"), ErrAgentRejected},
		{"offline", 503, nil, ErrAgentOffline},
		{"conflict", 409, nil, ErrAgentConflict},
		{"malformed", 200, []byte("{"), ErrAgentSelectionMismatch},
		{"absent capability", 200, selectionJSON(selectedWireResponse{OK: true, Selections: []SelectedCatalogEntry{base}}), ErrAgentSelectionMismatch},
		{"wrong capability", 200, selectionJSON(selectedWireResponse{OK: true, Capability: "other", Selections: []SelectedCatalogEntry{base}}), ErrAgentSelectionMismatch},
		{"same version changed catalog/image", 200, selectionJSON(selectedWireResponse{OK: true, Capability: SignedEntrySelectionCapability, Selections: []SelectedCatalogEntry{changed}}), ErrAgentSelectionMismatch},
		{"missing id", 200, selectionJSON(selectedWireResponse{OK: true, Capability: SignedEntrySelectionCapability}), ErrAgentSelectionMismatch},
		{"entry inconsistent", 200, selectionJSON(selectedWireResponse{OK: true, Capability: SignedEntrySelectionCapability, Selections: []SelectedCatalogEntry{wrongEntry}}), ErrAgentSelectionMismatch},
		{"duplicate id", 200, selectionJSON(selectedWireResponse{OK: true, Capability: SignedEntrySelectionCapability, Selections: []SelectedCatalogEntry{base, base}}), ErrAgentSelectionMismatch},
		{"duplicate aliases", 200, []byte(`{"ok":true,"OK":true,"capability":"signed-entry-selection-v1"}`), ErrAgentSelectionMismatch},
		{"unknown field", 200, []byte(`{"ok":true,"capability":"signed-entry-selection-v1","unknown":true}`), ErrAgentSelectionMismatch},
		{"case alias", 200, []byte(`{"ok":true,"Capability":"signed-entry-selection-v1"}`), ErrAgentSelectionMismatch},
		{"proof case alias", 200, bytes.Replace(selectionJSON(selectedWireResponse{OK: true, Capability: SignedEntrySelectionCapability, Selections: []SelectedCatalogEntry{base}}), []byte(`"catalog_sha256":`), []byte(`"Catalog_SHA256":`), 1), ErrAgentSelectionMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := 0
			a := selectionAgent(func(req *http.Request) (*http.Response, error) {
				n++
				if req.URL.Path != "/v1/catalog-selection" {
					t.Fatal("fallback/mutation")
				}
				return selectionResponse(tc.status, tc.body), nil
			})
			_, err := PreflightSelectedCatalog(ctx, a, p)
			if !errors.Is(err, tc.want) || n != 1 || strings.Contains(err.Error(), "sensitive") {
				t.Fatalf("wrong error %v, calls %d", err, n)
			}
		})
	}
	bad := p
	bad.CatalogSHA256 = "latest"
	n := 0
	a := selectionAgent(func(*http.Request) (*http.Response, error) { n++; return nil, errors.New("unexpected") })
	if _, err := PreflightSelectedCatalog(ctx, a, bad); !errors.Is(err, ErrAgentSelectionMismatch) || n != 0 {
		t.Fatal("invalid proof reached agent")
	}
	if _, err := ResolveCurrentCatalog(ctx, a, "other", &p); !errors.Is(err, ErrAgentSelectionMismatch) || n != 0 {
		t.Fatal("foreign id reached agent")
	}
}

func TestSelectedPrepareRejectsMismatchedProofAndReceipt(t *testing.T) {
	ctx := context.Background()
	p := proofFixture()
	r := selectedPrepareFixture()
	for _, tc := range []struct {
		name   string
		change func(*selectedWireResponse)
	}{
		{"no proof echo", func(w *selectedWireResponse) { w.Selection = nil }},
		{"proof changed", func(w *selectedWireResponse) {
			q := *w.Selection
			q.EntrySHA256 = strings.Repeat("1", 64)
			w.Selection = &q
		}},
		{"wrong id", func(w *selectedWireResponse) { w.Preparation.Instance = "other" }},
		{"wrong generation", func(w *selectedWireResponse) { w.Preparation.Generation++ }},
		{"wrong request key", func(w *selectedWireResponse) { w.Preparation.RequestKey = "other" }},
		{"wrong image", func(w *selectedWireResponse) { w.Preparation.ImageID = "sha256:" + strings.Repeat("2", 64) }},
		{"unresolved", func(w *selectedWireResponse) { w.Preparation.State = "unknown" }},
		{"active preparation", func(w *selectedWireResponse) { w.Preparation.Active = true }},
		{"missing container", func(w *selectedWireResponse) { w.Preparation.ContainerID = "" }},
		{"missing receipt", func(w *selectedWireResponse) { w.Preparation = nil }},
		{"both receipts", func(w *selectedWireResponse) { w.Activation = &SelectedActivation{} }},
		{"start intent not confirmed", func(w *selectedWireResponse) {
			w.Preparation = nil
			w.Activation = &SelectedActivation{Instance: r.Instance, Generation: r.Generation, RequestKey: r.RequestKey, StartIntent: true}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := preparedResponse(p, r)
			tc.change(&w)
			n := 0
			a := selectionAgent(func(req *http.Request) (*http.Response, error) {
				n++
				if req.URL.Path != "/v1/prepare-selected" {
					t.Fatal("fallback")
				}
				return selectionResponse(200, selectionJSON(w)), nil
			})
			if _, err := a.PrepareSelected(ctx, r, p); !errors.Is(err, ErrAgentSelectionMismatch) || n != 1 {
				t.Fatalf("invalid receipt %v", err)
			}
		})
	}
}
