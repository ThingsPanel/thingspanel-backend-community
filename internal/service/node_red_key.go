package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"project/internal/dal"
	"project/internal/model"
	"project/pkg/utils"
)

// Only the managed agent and backend share this operator-controlled path.
func NodeRedKeyPath() string {
	if os.Getenv("TP_NODE_RED_MANAGED") == "true" {
		return os.Getenv("TP_API_KEY_FILE")
	}
	return ""
}

func EnsureNodeRedKey(ctx context.Context, user *utils.UserClaims) error {
	path := NodeRedKeyPath()
	if path == "" {
		return nil
	} // legacy externally provisioned instance
	if !filepath.IsAbs(path) || user == nil || user.Delegated || user.Authority != "TENANT_ADMIN" || user.TenantID == "" || user.TenantID != os.Getenv("TP_NODE_RED_TENANT_ID") {
		return os.ErrPermission
	}
	raw, err := os.ReadFile(path)
	if err == nil {
		tenant, _, err := dal.VerifyOpenAPIKey(ctx, strings.TrimSpace(string(raw)))
		if err != nil || tenant != user.TenantID {
			return os.ErrPermission
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) || os.Getenv("TP_NODE_RED_NOTIFY_KEY_SHA256") != "" {
		return os.ErrPermission
	}
	// Never overwrite a provisioned credential, even on a concurrent install.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".nr-key-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	keys := OpenAPIKey{}
	key, err := keys.issue(&model.CreateOpenAPIKeyReq{TenantID: user.TenantID, Name: "Node-RED"}, user)
	if err != nil {
		return err
	}
	if _, err = tmp.WriteString(key.APIKey); err == nil {
		err = tmp.Sync()
	}
	if err == nil {
		err = os.Link(tmp.Name(), path)
	}
	if err != nil {
		return errors.Join(err, keys.DeleteOpenAPIKey(context.WithoutCancel(ctx), key.ID, user))
	}
	return nil
}
