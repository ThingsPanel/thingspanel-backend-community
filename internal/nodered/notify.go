package nodered

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"project/internal/service"
	"project/pkg/endpoint"
	"project/pkg/utils"
)

func notificationUser(c *endpoint.Call) *utils.UserClaims {
	raw, _ := c.Get("claims")
	user, _ := raw.(*utils.UserClaims)
	key := c.GetHeader("x-api-key")
	if user == nil || user.ID == "" || user.Delegated || user.Authority != "TENANT_ADMIN" ||
		user.TenantID == "" || user.TenantID != os.Getenv("TP_NODE_RED_TENANT_ID") || key == "" || c.GetHeader("x-token") != "" {
		return nil
	}
	digest := sha256.Sum256([]byte(key))
	expected := os.Getenv("TP_NODE_RED_NOTIFY_KEY_SHA256")
	if path := service.NodeRedKeyPath(); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(string(raw))), []byte(key)) != 1 {
			return nil
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		current, err := agentOperation(ctx, instanceID(user.TenantID), "status")
		if err != nil || current.State != "enabled" {
			return nil
		}
	} else if expected == "" {
		return nil
	}
	if expected != "" && subtle.ConstantTimeCompare([]byte(fmt.Sprintf("%x", digest)), []byte(expected)) != 1 {
		return nil
	}
	return user
}

func allowedPolicy(group string) bool {
	ids := os.Getenv("TP_NODE_RED_NOTIFY_GROUPS")
	if ids == "" {
		return service.NodeRedKeyPath() != "" && os.Getenv("TP_NODE_RED_NOTIFY_KEY_SHA256") == ""
	}
	for _, id := range strings.Split(ids, ",") {
		if group == strings.TrimSpace(id) {
			return true
		}
	}
	return false
}

func Policies(c *endpoint.Call) {
	c.Header("Cache-Control", "no-store")
	user := notificationUser(c)
	if user == nil {
		c.AbortWithStatus(403)
		return
	}
	policies, err := service.NodeRedPolicies(c.Request.Context(), user.TenantID)
	if err != nil {
		c.AbortWithStatus(503)
		return
	}
	out := make([]service.NodeRedPolicy, 0, len(policies))
	for _, p := range policies {
		if allowedPolicy(p.ID) {
			out = append(out, p)
		}
	}
	c.JSON(200, map[string]any{"code": 200, "data": out})
}

func Notify(c *endpoint.Call) {
	fail := func(code int) { c.JSON(code, map[string]any{"code": code, "message": http.StatusText(code)}) }
	user := notificationUser(c)
	if user == nil {
		fail(403)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16384)
	var n service.NodeRedNotification
	if c.DecodeJSON(&n) != nil || !n.Valid() {
		fail(400)
		return
	}
	if !allowedPolicy(n.GroupID) {
		fail(403)
		return
	}
	id, status := service.QueueNodeRedNotification(c.Request.Context(), user.TenantID, n)
	if status != http.StatusOK {
		fail(status)
		return
	}
	c.JSON(200, map[string]any{"code": 200, "message": "success", "data": map[string]any{"status": "accepted", "eventId": n.EventID, "notificationId": id}})
}
