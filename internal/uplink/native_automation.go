package uplink

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"project/internal/automationbridge"
	"project/internal/model"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
)

type automationInput struct {
	TriggerParamType string
	TriggerParam     []string
	TriggerValues    map[string]interface{}
}

const (
	envAutomationTimeout = "GOTP_AUTOMATION_TIMEOUT_MS"
	envAutomationQueue   = "GOTP_AUTOMATION_QUEUE"

	defaultAutomationTimeout = 5 * time.Second
	defaultAutomationQueue   = 1024
	nativeWorkers            = 4
)

// nativeForwarder posts uplinks to the automation service.
//
// Posting happens on a bounded queue drained by a few workers. The uplink path
// carries every sample a device produces, so it must never block on another
// service: a slow or unreachable engine costs dropped automation events, not
// delayed telemetry. Dropping is counted and logged instead of being silent.
type nativeForwarder struct {
	client  *automationbridge.Client
	queue   chan automationbridge.Uplink
	dropped uint64
	logger  *logrus.Logger
}

var (
	forwarderOnce sync.Once
	forwarder     *nativeForwarder
)

func DispatchAutomation(device *model.Device, ext automationInput) error {
	if device == nil {
		return fmt.Errorf("automation dispatch: nil device")
	}
	f := sharedForwarder()
	if f == nil {
		return fmt.Errorf("native automation forwarder unavailable")
	}
	return f.enqueue(device, ext)
}

func sharedForwarder() *nativeForwarder {
	cfg, err := automationbridge.ReadConfig()
	if err != nil {
		return nil
	}
	forwarderOnce.Do(func() {
		timeout := defaultAutomationTimeout
		if raw := strings.TrimSpace(os.Getenv(envAutomationTimeout)); raw != "" {
			if ms, err := strconv.Atoi(raw); err == nil && ms > 0 {
				timeout = time.Duration(ms) * time.Millisecond
			}
		}
		size := defaultAutomationQueue
		if raw := strings.TrimSpace(os.Getenv(envAutomationQueue)); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				size = n
			}
		}
		client, err := automationbridge.NewClientWithTimeout(timeout)
		if err != nil {
			return
		}
		f := &nativeForwarder{
			client: client,
			queue:  make(chan automationbridge.Uplink, size),
			logger: logrus.StandardLogger(),
		}
		for i := 0; i < nativeWorkers; i++ {
			go f.run()
		}
		logrus.WithFields(logrus.Fields{
			"base_url": cfg.BaseURL,
			"queue":    size,
			"workers":  nativeWorkers,
		}).Info("原生自动化转发已启动")
		forwarder = f
	})
	return forwarder
}

// DroppedAutomationUplinks reports how many uplinks were shed because the queue
// was full. Exposed for diagnostics and tests.
func DroppedAutomationUplinks() uint64 {
	f := sharedForwarder()
	if f == nil {
		return 0
	}
	return atomic.LoadUint64(&f.dropped)
}

func (f *nativeForwarder) enqueue(device *model.Device, ext automationInput) error {
	req, err := buildNativeUplink(device, ext, time.Now().UTC())
	if err != nil {
		return err
	}
	select {
	case f.queue <- req:
		return nil
	default:
		n := atomic.AddUint64(&f.dropped, 1)
		// Only the first drop of a burst is logged at error level; the rest are
		// counted. A full queue is one incident, not one incident per sample.
		if n == 1 || n%1000 == 0 {
			f.logger.WithFields(logrus.Fields{
				"device_id": device.ID,
				"dropped":   n,
			}).Error("自动化转发队列已满，本次上报未进入规则引擎")
		}
		return fmt.Errorf("automation dispatch queue is full")
	}
}

func (f *nativeForwarder) run() {
	for req := range f.queue {
		if err := f.client.Deliver(context.Background(), req); err != nil {
			f.logger.WithError(err).WithFields(logrus.Fields{
				"device_id": req.DeviceID,
				"class":     req.Class,
			}).Warn("原生自动化转发失败")
		}
	}
}

// buildNativeUplink translates the device trigger payload into the
// automation service's uplink envelope.
//
// The values are already post-transform: the uplink pipeline applied unit
// conversion and the thing-model mapping before reaching here, so the service
// never re-interprets a raw payload.
func buildNativeUplink(device *model.Device, ext automationInput, observed time.Time) (automationbridge.Uplink, error) {
	req := automationbridge.Uplink{
		TenantID:   device.TenantID,
		MessageID:  uuid.NewString(),
		DeviceID:   device.ID,
		ObservedAt: observed.Format(time.RFC3339Nano),
		Source:     "community-uplink",
	}

	switch ext.TriggerParamType {
	case model.TRIGGER_PARAM_TYPE_TEL, model.TRIGGER_PARAM_TYPE_TELEMETRY:
		req.Class = "telemetry"
	case model.TRIGGER_PARAM_TYPE_ATTR, model.TRIGGER_PARAM_TYPE_ATTRIBUTES:
		req.Class = "attribute"
	case model.TRIGGER_PARAM_TYPE_EVT, model.TRIGGER_PARAM_TYPE_EVENT:
		req.Class = "event"
	case model.TRIGGER_PARAM_TYPE_STATUS:
		req.Class = "status"
	default:
		return req, fmt.Errorf("unsupported trigger param type %q", ext.TriggerParamType)
	}

	values, params, err := nativeValues(req.Class, ext)
	if err != nil {
		return req, err
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return req, err
	}
	req.Values = string(encoded)
	if params != nil {
		encodedParams, err := json.Marshal(params)
		if err != nil {
			return req, err
		}
		req.Params = string(encodedParams)
	}
	return req, nil
}

// nativeValues produces the value object each class expects.
//
// Telemetry and attributes are already key→value. Events carry their identifier
// in the value object and their parameters separately. Status is a single
// online/offline bit, which the old engine spelled "ON-LINE"/"OFF-LINE".
func nativeValues(class string, ext automationInput) (map[string]interface{}, map[string]interface{}, error) {
	switch class {
	case "telemetry", "attribute":
		if len(ext.TriggerValues) == 0 {
			return nil, nil, fmt.Errorf("no values to forward")
		}
		return ext.TriggerValues, nil, nil

	case "event":
		if len(ext.TriggerParam) == 0 {
			return nil, nil, fmt.Errorf("event uplink has no identifier")
		}
		method := ext.TriggerParam[0]
		return automationbridge.EventValues(method, ext.TriggerValues[method])

	case "status":
		online, ok := ext.TriggerValues["login"]
		if !ok {
			return nil, nil, fmt.Errorf("status uplink has no login value")
		}
		switch v := online.(type) {
		case string:
			upper := strings.ToUpper(strings.TrimSpace(v))
			return map[string]interface{}{"online": upper == "ON-LINE"}, nil, nil
		case bool:
			return map[string]interface{}{"online": v}, nil, nil
		}
		return nil, nil, fmt.Errorf("unrecognised status value %v", online)
	}
	return nil, nil, fmt.Errorf("unsupported class %q", class)
}
