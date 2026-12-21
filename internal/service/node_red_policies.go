package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"project/pkg/global"
	"time"
)

type NodeRedPolicy struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func policyKey(tenant string) string { return "nr:policies:" + tenant }

// Read the directory in the administrator's session. Only display names and
// IDs are cached. The notification owner still checks each dispatch.
func RefreshNodeRedPolicies(ctx context.Context, tenant, token string) {
	if global.REDIS == nil || tenant == "" || token == "" {
		return
	}
	origin, err := notificationServiceOrigin(os.Getenv("NOTIFICATION_ENCORE_BASE_URL"))
	if err != nil {
		return
	}
	client, err := notificationHTTPClient()
	if err != nil {
		return
	}
	origin.Path = "/api/v2/notification-default-policy"
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin.String(), nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return
	}
	var dir struct {
		Code int
		Data struct {
			AvailablePolicies []struct {
				NativeGroupID, Name, EventType string
				Ready, Published               bool
			}
		}
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&dir) != nil || dir.Code != 200 {
		return
	}
	items := []NodeRedPolicy{}
	for _, p := range dir.Data.AvailablePolicies {
		if p.Published && p.Ready && p.EventType == "direct" && p.NativeGroupID != "" {
			items = append(items, NodeRedPolicy{p.NativeGroupID, p.Name})
		}
	}
	data, err := json.Marshal(items)
	if err == nil {
		global.REDIS.Set(ctx, policyKey(tenant), data, 24*time.Hour)
	}
}

func NodeRedPolicies(ctx context.Context, tenant string) ([]NodeRedPolicy, error) {
	if global.REDIS == nil {
		return nil, errors.New("policy cache unavailable")
	}
	data, err := global.REDIS.Get(ctx, policyKey(tenant)).Bytes()
	if err != nil {
		return nil, err
	}
	var items []NodeRedPolicy
	err = json.Unmarshal(data, &items)
	return items, err
}
