package automation

import (
	"encoding/json"
	"hash/fnv"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"encore.app/automation/domain"
	"encore.app/automation/runtime"
	"encore.app/automation/store"

	"github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation/ingress"
)

// OwnerTelemetryBatch accepts direct telemetry and status from the authenticated owner.
//
//encore:api public raw method=POST path=/internal/automation/telemetry-batch
func (s *Service) OwnerTelemetryBatch(w http.ResponseWriter, r *http.Request) {
	tenant, ok := authorizeOwnerUplink(r)
	if !ok {
		http.Error(w, "unauthorized", 401)
		return
	}
	var batch []UplinkRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&batch) != nil || len(batch) == 0 || len(batch) > 768 || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid batch", 400)
		return
	}
	rt, err := s.rtOrErr()
	if err != nil || rt.Store().MySQL {
		http.Error(w, "batch unavailable", 501)
		return
	}
	ctx := r.Context()
	defs, err := rt.Store().ActiveDefinitions(ctx, tenant)
	if err != nil {
		http.Error(w, "subscriptions unavailable", 500)
		return
	}
	subscribedOnly := subscribedOnlyEnabled() && independentAlarms(defs)
	var index alarmIndex
	if subscribedOnly {
		index = indexAlarms(defs)
	}
	var packets [][]store.IngestEvent
	var bulk []store.IngestEvent
	var evaluate [][]store.IngestEvent
	flush := func() error {
		if len(evaluate) > 0 {
			misses, native := index.split(evaluate)
			projected, err := rt.Store().ProjectAlarmMisses(ctx, misses)
			if err != nil {
				return err
			}
			if projected {
				evaluate = native
			}
		}
		if len(evaluate) > 0 {
			err := partitionPackets(evaluate, func(group [][]store.IngestEvent) error {
				for _, packet := range group {
					for _, ev := range packet {
						if _, err := rt.Ingest(ctx, ev); err != nil {
							return err
						}
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			evaluate = evaluate[:0]
		}
		if err := projectByDevice(packets, func(group [][]store.IngestEvent) error { return rt.Store().ProjectPackets(ctx, group) }); err != nil {
			return err
		}
		packets = packets[:0]
		err := rt.Store().ProjectUnsubscribed(ctx, bulk, runtime.StatusCoalesce)
		bulk = bulk[:0]
		return err
	}
	for _, req := range batch {
		var values map[string]any
		if (req.Class != "telemetry" && req.Class != "status") || req.MessageID == "" || req.DeviceID == "" || req.ObservedAt.IsZero() || req.Params != "" || req.GatewayID != "" || req.Quality != "" || req.CausalHop != 0 || req.CausalRoot != "" || len(req.Units) > 0 || json.Unmarshal([]byte(req.Values), &values) != nil || len(values) == 0 {
			http.Error(w, "invalid telemetry", 400)
			return
		}
		events, e := ingress.Normalize(ingress.Class(req.Class), ingress.Envelope{TenantID: tenant, DeviceID: req.DeviceID, MessageID: req.MessageID, ObservedAt: req.ObservedAt, Values: values, Source: req.Source}, time.Now().UTC())
		if e != nil {
			http.Error(w, "invalid telemetry", 400)
			return
		}
		// Opt-in: the business receipt and history remain authoritative for
		// unreferenced signals. Always normalize and inspect recovery rules too.
		if subscribedOnly && req.Class == "telemetry" {
			if len(bulk) > 0 && flush() != nil {
				http.Error(w, "projection failed", 500)
				return
			}
			var matches []store.IngestEvent
			for i := range events {
				if len(index[alarmKey{events[i].DeviceID, events[i].Key}]) > 0 {
					matches = append(matches, events[i])
				}
			}
			if len(matches) > 0 {
				evaluate = append(evaluate, matches)
			}
			continue
		}
		if req.Class == "telemetry" && len(events) > 1 && !needsEvaluation(defs, events) {
			if len(bulk) > 0 && flush() != nil {
				http.Error(w, "projection failed", 500)
				return
			}
			packets = append(packets, events)
			continue
		}
		if (len(packets) > 0 || len(evaluate) > 0) && flush() != nil {
			http.Error(w, "packet projection failed", 500)
			return
		}
		for i, event := range events {
			if !needsEvaluation(defs, events[i:i+1]) {
				bulk = append(bulk, event)
				continue
			}
			if flush() != nil {
				http.Error(w, "projection failed", 500)
				return
			}
			if _, e = rt.Ingest(ctx, event); e != nil {
				http.Error(w, "evaluation failed", 500)
				return
			}
		}
	}
	if flush() != nil {
		http.Error(w, "projection failed", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]int{"messages": len(batch)})
}

func needsEvaluation(defs []domain.Definition, events []store.IngestEvent) bool {
	return matchesSignal(defs, events, true)
}

// Cross-device conditions may read state outside the trigger subject scope.
func referencesSignal(defs []domain.Definition, events []store.IngestEvent) bool {
	return matchesSignal(defs, events, false)
}

func matchesSignal(defs []domain.Definition, events []store.IngestEvent, restrictScope bool) bool {
	for _, ev := range events {
		device := ev.DeviceID
		for _, d := range defs {
			if scope := d.TriggerScope; restrictScope && scope != nil && len(scope.DeviceConfigIDs) == 0 && !scope.Matches(device, "") {
				continue
			}
			for _, tr := range []*domain.Trigger{&d.Trigger, d.Recovery} {
				if tr == nil {
					continue
				}
				for _, g := range tr.Groups {
					for _, c := range g.Conditions {
						if c.Key == ev.Key && c.Signal == ev.Signal && (c.Source != "device" || c.DeviceID == device) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

// Each flush contains only complete packets with no trigger or recovery
// subscription. Wait even on partial failure: no projection may outlive
// this barrier or race a later condition evaluation or delivery retry.
func projectByDevice(packets [][]store.IngestEvent, project func([][]store.IngestEvent) error) error {
	if len(packets) == 0 {
		return nil
	}
	if len(packets) < 128 {
		return project(packets)
	}
	return partitionPackets(packets, project)
}

func partitionPackets(packets [][]store.IngestEvent, project func([][]store.IngestEvent) error) error {
	var groups [4][][]store.IngestEvent
	for _, packet := range packets {
		h := fnv.New32a()
		_, _ = h.Write([]byte(packet[0].DeviceID))
		n := h.Sum32() % uint32(len(groups))
		groups[n] = append(groups[n], packet)
	}
	var wg sync.WaitGroup
	var errs [len(groups)]error
	for i, group := range groups {
		if len(group) == 0 {
			continue
		}
		wg.Add(1)
		go func(i int, group [][]store.IngestEvent) { defer wg.Done(); errs[i] = project(group) }(i, group)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// Fail closed for templates, cross-device state, step guards and mixed workflows.
func independentAlarms(defs []domain.Definition) bool {
	for _, d := range defs {
		if d.Kind == domain.KindAlarm && len(d.Steps) == 0 && len(d.Trigger.Groups) == 0 && d.Recovery == nil {
			continue
		}
		if d.Kind != domain.KindAutomation || d.Scope != domain.ScopeDevice || d.Mode != domain.ModeParallel || d.Recovery != nil || d.TriggerScope != nil || len(d.Trigger.Groups) != 1 || len(d.Trigger.Groups[0].Conditions) != 1 || len(d.Steps) != 1 || len(d.Params) != 0 {
			return false
		}
		c, step := d.Trigger.Groups[0].Conditions[0], d.Steps[0]
		if c.Source != "device" || c.DeviceID == "" || c.Signal != domain.SignalTelemetry || step.Kind != domain.StepAlarm || step.DeviceRef != c.DeviceID || step.Guard != nil || step.Condition != nil || len(step.Then)+len(step.Else) != 0 {
			return false
		}
	}
	return true
}

type alarmKey struct{ device, key string }
type alarmIndex map[alarmKey][]domain.Trigger

// Call only for a tenant snapshot accepted by independentAlarms.
func indexAlarms(defs []domain.Definition) alarmIndex {
	idx := make(alarmIndex, len(defs))
	for _, d := range defs {
		if d.Kind != domain.KindAutomation {
			continue
		}
		c := d.Trigger.Groups[0].Conditions[0]
		k := alarmKey{c.DeviceID, c.Key}
		idx[k] = append(idx[k], d.Trigger)
	}
	return idx
}

// Do not move any event of a repeated device ahead of an earlier hit.
// Only a single event on an independent device can take the bulk path.
func (idx alarmIndex) split(packets [][]store.IngestEvent) (misses []store.IngestEvent, native [][]store.IngestEvent) {
	counts := make(map[string]int, len(packets))
	for _, p := range packets {
		counts[p[0].DeviceID] += len(p)
	}
	for _, p := range packets {
		e := p[0]
		if counts[e.DeviceID] == 1 && idx.falseInput(e) {
			misses = append(misses, e)
		} else {
			native = append(native, p)
		}
	}
	return
}

func (idx alarmIndex) falseInput(e store.IngestEvent) bool {
	ts := idx[alarmKey{e.DeviceID, e.Key}]
	if len(ts) == 0 || e.Signal != domain.SignalTelemetry || e.Quality != domain.QualityGood {
		return false
	}
	sample := domain.Sample{DeviceID: e.DeviceID, Signal: e.Signal, Key: e.Key, Value: e.Value, Unit: e.Unit, ObservedAt: e.ObservedAt, Quality: e.Quality}
	ctx := domain.EvalContext{SelfDeviceID: e.DeviceID, Trigger: &sample, Now: time.Now().UTC(), Lookup: func(string, domain.SignalKind, string) (domain.Sample, bool, error) {
		return domain.Sample{}, false, nil
	}}
	for _, t := range ts {
		if t.For.Std() != 0 || domain.Evaluate(t, ctx).Verdict != domain.VerdictFalse {
			return false
		}
	}
	return true
}

func subscribedOnlyEnabled() bool {
	value := strings.TrimSpace(os.Getenv("TP_AUTOMATION_SUBSCRIBED_ONLY"))
	return value == "" || value == "1" || strings.EqualFold(value, "true")
}
