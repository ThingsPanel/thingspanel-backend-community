package automationbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// DeliverTelemetry keeps message IDs stable across partial retries and rolling upgrades.
func (c *Client) DeliverTelemetry(ctx context.Context, batch []Uplink) error {
	if len(batch) == 0 {
		return nil
	}
	for _, e := range batch {
		if (e.Class != "telemetry" && e.Class != "status") || e.TenantID != batch[0].TenantID {
			return errors.New("invalid telemetry batch")
		}
	}
	// Keep the batch deadline below the 30-second dispatch lease.
	sender := *c
	httpClient := *c.http
	httpClient.Timeout = 22 * time.Second
	sender.http = &httpClient
	resp, err := sender.post(ctx, "/internal/automation/telemetry-batch", batch[0].TenantID, batch)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 || resp.StatusCode == 501 || resp.StatusCode == 413 {
		for _, e := range batch {
			if err = c.Deliver(ctx, e); err != nil {
				return err
			}
		}
		return nil
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("native telemetry batch HTTP %d", resp.StatusCode)
	}
	var ack struct {
		Messages int `json:"messages"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&ack) != nil || ack.Messages != len(batch) {
		return errors.New("invalid telemetry batch receipt")
	}
	return nil
}
