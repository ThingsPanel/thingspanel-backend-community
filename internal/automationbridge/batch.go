package automationbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// DeliverTelemetry keeps message IDs stable when an oversized batch must be split.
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
	if resp.StatusCode == http.StatusRequestEntityTooLarge {
		for _, e := range batch {
			if err = c.Deliver(ctx, e); err != nil {
				return err
			}
		}
		return nil
	}
	if resp.StatusCode != http.StatusOK {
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
