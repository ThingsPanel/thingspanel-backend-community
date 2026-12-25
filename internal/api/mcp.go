package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"project/internal/dal"
	"project/internal/middleware"
	"project/pkg/endpoint"
	"project/pkg/global"
	"project/pkg/utils"
)

const mcpVersion = "0.2.0"

var mcpClient = &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func mcpAllowed(role, path string) bool {
	return role == "SUPER_ADMIN" || (path == "/api/v1/mcp" && role == "TENANT_ADMIN")
}

func RegisterMCPRoutes(r *endpoint.Catalog) {
	g := r.Group("/api/v1/mcp", func(c *endpoint.Call) {
		if c.Request.URL.Path == "/api/v1/mcp" {
			h := c.GetHeader("Authorization")
			if len(c.Request.Header.Values("Authorization")) != 1 || !strings.HasPrefix(h, "Bearer ") || c.GetHeader("Origin") != "" {
				c.AbortWithStatus(401)
				return
			}
			c.Request.Header.Set("x-token", strings.TrimSpace(h[7:]))
		}
		if len(c.Request.Header.Values("x-token")) != 1 || c.GetHeader("x-token") == "" {
			c.AbortWithStatus(401)
		}
	}, middleware.JWTAuth(), func(c *endpoint.Call) {
		claims, _ := c.MustGet("claims").(*utils.UserClaims)
		if claims == nil || claims.Delegated {
			c.AbortWithStatus(403)
			return
		}
		user, err := dal.GetUsersById(claims.ID)
		identity, ok := currentPlatformIdentity(claims, user)
		if err != nil || !ok || !mcpAllowed(identity.Role, c.Request.URL.Path) {
			c.AbortWithStatus(403)
			return
		}
		c.Header("Cache-Control", "no-store")
	})
	g.GET("/status", mcpManage)
	g.POST("/install", mcpManage)
	g.POST("/uninstall", mcpManage)
	g.POST("", mcpCall)
}

func mcpHealthy(ctx context.Context, base string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/health", nil)
	if err != nil {
		return false
	}
	res, err := mcpClient.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var data struct{ Version string }
	return res.StatusCode == 200 && json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&data) == nil && data.Version == mcpVersion
}

type mcpInstallation struct {
	Version string `gorm:"primaryKey"`
}

func mcpInstalled(ctx context.Context) (bool, error) {
	db := global.DB.WithContext(ctx)
	if !db.Migrator().HasTable(&mcpInstallation{}) {
		return false, nil
	}
	var count int64
	err := db.Model(&mcpInstallation{}).Where("version = ?", mcpVersion).Count(&count).Error
	return count > 0, err
}
func mcpManage(c *endpoint.Call) {
	ctx := c.Request.Context()
	available := mcpHealthy(ctx, os.Getenv("TP_MCP_URL"))
	db := global.DB.WithContext(ctx)
	var err error
	switch c.Request.URL.Path {
	case "/api/v1/mcp/install":
		if !available {
			c.JSON(503, map[string]any{"code": 503, "message": "MCP 服务不可用或版本不匹配"})
			return
		}
		if err = db.AutoMigrate(&mcpInstallation{}); err == nil {
			err = db.Where("version = ?", mcpVersion).FirstOrCreate(&mcpInstallation{Version: mcpVersion}).Error
		}
	case "/api/v1/mcp/uninstall":
		if db.Migrator().HasTable(&mcpInstallation{}) {
			err = db.Where("version = ?", mcpVersion).Delete(&mcpInstallation{}).Error
		}
	}
	installed, readErr := mcpInstalled(ctx)
	if err != nil || readErr != nil {
		c.AbortWithStatus(500)
		return
	}
	c.JSON(200, map[string]any{"code": 200, "data": map[string]any{"version": mcpVersion, "available": available, "installed": installed}})
}

func mcpCall(c *endpoint.Call) {
	ctx := c.Request.Context()
	installed, err := mcpInstalled(ctx)
	if err != nil || !installed {
		c.AbortWithStatus(503)
		return
	}
	req, err := http.NewRequestWithContext(ctx, "POST", os.Getenv("TP_MCP_URL")+"/mcp", http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if err != nil {
		c.AbortWithStatus(503)
		return
	}
	req.Header.Set("Authorization", "Bearer "+c.GetHeader("x-token"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if protocol := c.GetHeader("MCP-Protocol-Version"); protocol != "" {
		req.Header.Set("MCP-Protocol-Version", protocol)
	}
	res, err := mcpClient.Do(req)
	if err != nil {
		c.AbortWithStatus(502)
		return
	}
	defer res.Body.Close()
	c.DataFromReader(res.StatusCode, res.ContentLength, "application/json", res.Body, nil)
}
