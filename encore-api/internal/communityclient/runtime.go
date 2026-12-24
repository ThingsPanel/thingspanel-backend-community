package communityclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// Typed runtime reads used by the native v2 device runtime adapter. They keep the
// legacy JSON value tokens (json.RawMessage) instead of stringifying them.

type legacyEnvelope struct {
	Code int             `json:"code"`
	Data json.RawMessage `json:"data"`
}

func decodeEnvelope(raw json.RawMessage) (json.RawMessage, error) {
	var env legacyEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("legacy response is not a JSON envelope: %w", err)
	}
	if env.Code != 200 {
		return nil, fmt.Errorf("%w: legacy response code=%d", ErrRejected, env.Code)
	}
	return env.Data, nil
}

// GetOnlineFlag returns the legacy is_online flag (0 offline, 1 online).
func (c *Client) GetOnlineFlag(ctx context.Context, deviceID string) (int, error) {
	raw, err := c.GetDeviceOnlineStatus(ctx, deviceID)
	if err != nil {
		return 0, err
	}
	data, err := decodeEnvelope(raw)
	if err != nil {
		return 0, err
	}
	var out map[string]int
	if err := json.Unmarshal(data, &out); err != nil {
		return 0, fmt.Errorf("legacy online status has an unexpected shape: %w", err)
	}
	flag, ok := out["is_online"]
	if !ok || (flag != 0 && flag != 1) {
		return 0, errors.New("legacy online status is missing a valid is_online flag")
	}
	return flag, nil
}

// ErrConnectivityUnsupported means this broker profile cannot provide evidence.
var ErrConnectivityUnsupported = fmt.Errorf("%w: broker connectivity evidence unsupported", ErrRejected)

// GetConnectivity reads the state owner's current evidence, not the legacy
// binary projection. A stale observation never proves online or offline. The
// owner also supports activity-based devices, whose fresh online evidence need
// not have a physical MQTT connection. Do not reinterpret its connection count.
func (c *Client) GetConnectivity(ctx context.Context, deviceID string) (string, error) {
	token, err := c.Login(ctx)
	if err != nil {
		return "", err
	}
	raw, err := c.doRaw(ctx, "GET", "/api/v1/device/status/evidence/"+url.PathEscape(deviceID), token, nil)
	if err != nil {
		return "", err
	}
	data, err := decodeEnvelope(raw)
	if err != nil {
		return "", err
	}
	var evidence struct {
		DeviceID    string    `json:"device_id"`
		Status      string    `json:"status"`
		Fresh       *bool     `json:"fresh"`
		Connections *int64    `json:"connections"`
		Source      string    `json:"source"`
		AsOf        time.Time `json:"as_of"`
	}
	if json.Unmarshal(data, &evidence) != nil || evidence.DeviceID != deviceID || evidence.Source != "ingress_v1" ||
		evidence.Fresh == nil || evidence.Connections == nil || *evidence.Connections < 0 || evidence.AsOf.IsZero() ||
		(evidence.Status != "online" && evidence.Status != "offline" && evidence.Status != "unknown") {
		return "", errors.New("runtime connectivity evidence is invalid")
	}
	if !*evidence.Fresh {
		return "unknown", nil
	}
	return evidence.Status, nil
}

// CurrentReading is one latest-telemetry row. Value is the original JSON token
// (number, boolean or string), or "null" when the legacy row carried no value.
type CurrentReading struct {
	Key   string
	Ts    time.Time
	Value json.RawMessage
}

func (c *Client) GetTelemetryCurrentReadings(ctx context.Context, deviceID string) ([]CurrentReading, error) {
	return c.currentReadings(ctx, "/api/v1/telemetry/datas/current/", deviceID)
}

// GetAttributeCurrentReadings returns the latest stored value of every attribute key.
func (c *Client) GetAttributeCurrentReadings(ctx context.Context, deviceID string) ([]CurrentReading, error) {
	return c.currentReadings(ctx, "/api/v1/attribute/datas/", deviceID)
}

func (c *Client) currentReadings(ctx context.Context, prefix, deviceID string) ([]CurrentReading, error) {
	token, err := c.Login(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := c.doRaw(ctx, "GET", prefix+url.PathEscape(deviceID), token, nil)
	if err != nil {
		return nil, err
	}
	data, err := decodeEnvelope(raw)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Key   string          `json:"key"`
		Ts    time.Time       `json:"ts"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, fmt.Errorf("legacy current readings have an unexpected shape: %w", err)
	}
	out := make([]CurrentReading, 0, len(rows))
	for _, row := range rows {
		if row.Key == "" || row.Ts.IsZero() {
			return nil, errors.New("legacy current reading row is missing key or timestamp")
		}
		value := row.Value
		if len(value) == 0 {
			value = json.RawMessage("null")
		}
		out = append(out, CurrentReading{Key: row.Key, Ts: row.Ts, Value: value})
	}
	return out, nil
}

// EventRecord is one reported event row.
type EventRecord struct {
	ID       string
	Identify string
	T        time.Time
	Datum    *string
}

// SubmitCommand publishes a command through the Community downlink and returns the
// message_id that identifies it in the status endpoint. value is the JSON text of the
// command parameters ("" sends no params). A non-empty idempotencyKey makes a repeated
// submission return the same message_id instead of sending the command again.
func (c *Client) SubmitCommand(ctx context.Context, deviceID, identify, value, idempotencyKey string, timeout ...int) (string, error) {
	token, err := c.Login(ctx)
	if err != nil {
		return "", err
	}
	body := struct {
		DeviceID          string  `json:"device_id"`
		Identify          string  `json:"identify"`
		Value             *string `json:"value,omitempty"`
		AckTimeoutSeconds *int    `json:"ack_timeout_seconds,omitempty"`
		IdempotencyKey    string  `json:"idempotency_key,omitempty"`
	}{DeviceID: deviceID, Identify: identify, IdempotencyKey: idempotencyKey}
	if len(timeout) > 0 {
		if len(timeout) != 1 || timeout[0] < 1 || timeout[0] > 300 {
			return "", errors.New("invalid acknowledgement timeout")
		}
		body.AckTimeoutSeconds = &timeout[0]
	}
	if value != "" {
		body.Value = &value
	}
	raw, err := c.doRaw(ctx, "POST", "/api/v1/command/datas/pub", token, body)
	if err != nil {
		return "", err
	}
	data, err := decodeEnvelope(raw)
	if err != nil {
		return "", err
	}
	var out struct {
		MessageID string `json:"message_id"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.MessageID == "" {
		return "", errors.New("legacy command response is missing message_id")
	}
	return out.MessageID, nil
}

// CommandStatus is the Community delivery status of one command. Status is one of
// accepted, published, publish_failed, device_succeeded, device_failed, timeout,
// not_found or unknown.
type CommandStatus struct {
	DeviceID     string
	ExpectedID   string
	Status       string
	ErrorMessage *string
}

func (c *Client) GetCommandStatus(ctx context.Context, messageID string) (CommandStatus, error) {
	token, err := c.Login(ctx)
	if err != nil {
		return CommandStatus{}, err
	}
	raw, err := c.doRaw(ctx, "GET", "/api/v1/command/datas/status/"+url.PathEscape(messageID), token, nil)
	if err != nil {
		return CommandStatus{}, err
	}
	data, err := decodeEnvelope(raw)
	if err != nil {
		return CommandStatus{}, err
	}
	var out struct {
		DeviceID     string  `json:"device_id"`
		ExpectedID   string  `json:"expected_id"`
		MessageID    string  `json:"message_id"`
		Status       string  `json:"status"`
		ErrorMessage *string `json:"error_message"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.Status == "" || out.MessageID != messageID {
		return CommandStatus{}, errors.New("legacy command status has an unexpected shape")
	}
	return CommandStatus{DeviceID: out.DeviceID, ExpectedID: out.ExpectedID, Status: out.Status, ErrorMessage: out.ErrorMessage}, nil
}

// StatusChange is one stored online/offline transition.
type StatusChange struct {
	ID         int64
	Online     bool
	ChangeTime time.Time
}

// ListStatusHistory pages the stored transitions, newest first. fromSec filters
// change_time >= fromSec (whole seconds); status nil means both.
func (c *Client) ListStatusHistory(ctx context.Context, deviceID string, page, pageSize int, fromSec *int64, online *bool) ([]StatusChange, int64, error) {
	token, err := c.Login(ctx)
	if err != nil {
		return nil, 0, err
	}
	q := url.Values{}
	q.Set("device_id", deviceID)
	q.Set("page", itoa(page))
	q.Set("page_size", itoa(pageSize))
	if fromSec != nil {
		q.Set("start_time", strconv.FormatInt(*fromSec, 10))
	}
	if online != nil {
		if *online {
			q.Set("status", "1")
		} else {
			q.Set("status", "0")
		}
	}
	raw, err := c.doRaw(ctx, "GET", "/api/v1/device/status/history?"+q.Encode(), token, nil)
	if err != nil {
		return nil, 0, err
	}
	data, err := decodeEnvelope(raw)
	if err != nil {
		return nil, 0, err
	}
	var body struct {
		Total int64 `json:"total"`
		List  []struct {
			ID         int64     `json:"id"`
			Status     *int      `json:"status"`
			ChangeTime time.Time `json:"change_time"`
		} `json:"list"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return nil, 0, fmt.Errorf("legacy status history has an unexpected shape: %w", err)
	}
	out := make([]StatusChange, 0, len(body.List))
	for _, row := range body.List {
		if row.ID <= 0 || row.Status == nil || (*row.Status != 0 && *row.Status != 1) || row.ChangeTime.IsZero() {
			return nil, 0, errors.New("legacy status history row is missing id, status or time")
		}
		out = append(out, StatusChange{ID: row.ID, Online: *row.Status == 1, ChangeTime: row.ChangeTime})
	}
	return out, body.Total, nil
}

// ExpectedRecord is one Community "send when the device comes online" message.
type ExpectedRecord struct {
	DeviceID  string
	MessageID string
	ID        string
	Status    string // pending, sent or expired
}

// HistoryReading is one stored telemetry sample.
type HistoryReading struct {
	Key   string
	Ts    time.Time
	Value json.RawMessage
}

// ListTelemetryHistory pages one key's stored samples, newest first, for the
// inclusive millisecond range [startMs, endMs]. Community's time-series backends
// ignore paging and return the whole range, so a list longer than pageSize is
// sliced here and total is the full length.
func (c *Client) ListTelemetryHistory(ctx context.Context, deviceID, key string, startMs, endMs int64, page, pageSize int) ([]HistoryReading, int64, error) {
	token, err := c.Login(ctx)
	if err != nil {
		return nil, 0, err
	}
	q := url.Values{}
	q.Set("device_id", deviceID)
	q.Set("key", key)
	q.Set("start_time", strconv.FormatInt(startMs, 10))
	q.Set("end_time", strconv.FormatInt(endMs, 10))
	q.Set("page", itoa(page))
	q.Set("page_size", itoa(pageSize))
	raw, err := c.doRaw(ctx, "GET", "/api/v1/telemetry/datas/history/page?"+q.Encode(), token, nil)
	if err != nil {
		return nil, 0, err
	}
	data, err := decodeEnvelope(raw)
	if err != nil {
		return nil, 0, err
	}
	var body struct {
		Total int64 `json:"total"`
		List  []struct {
			Ts    int64           `json:"ts"`
			Key   string          `json:"key"`
			Value json.RawMessage `json:"value"`
		} `json:"list"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return nil, 0, fmt.Errorf("legacy telemetry history has an unexpected shape: %w", err)
	}
	rows := body.List
	total := body.Total
	if len(rows) > pageSize {
		total = int64(len(rows))
		start := (page - 1) * pageSize
		if start >= len(rows) {
			rows = nil
		} else {
			end := start + pageSize
			if end > len(rows) {
				end = len(rows)
			}
			rows = rows[start:end]
		}
	}
	out := make([]HistoryReading, 0, len(rows))
	for _, row := range rows {
		if row.Ts <= 0 || row.Key == "" {
			return nil, 0, errors.New("legacy telemetry history row is missing key or timestamp")
		}
		value := row.Value
		if len(value) == 0 {
			value = json.RawMessage("null")
		}
		out = append(out, HistoryReading{Key: row.Key, Ts: time.UnixMilli(row.Ts).UTC(), Value: value})
	}
	return out, total, nil
}
