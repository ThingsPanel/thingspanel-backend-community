package system

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"encore.app/internal/authcore"
)

// Matches pkg/global.VERSION_NUMBER for this release. The ledger is checked
// against the release, never used to determine its own expected version.
const readinessSchemaVersion = 25

type readinessCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
}

type readinessReport struct {
	Ready         bool             `json:"ready"`
	SchemaVersion int              `json:"schema_version"`
	Checks        []readinessCheck `json:"checks"`
}

// Health reports readiness of the native account database and session store.
// No credentials or connection errors are included in this public response.
//
//encore:api public raw method=GET path=/health
func Health(w http.ResponseWriter, r *http.Request) {
	rt, err := authcore.Load()
	var core *authcore.Service
	if err == nil && rt != nil {
		core = rt.Core
	}
	serveReadiness(w, r, core)
}

func serveReadiness(w http.ResponseWriter, r *http.Request, core *authcore.Service) {
	var accounts *authcore.SQLAccounts
	if core != nil {
		accounts, _ = core.Accounts.(*authcore.SQLAccounts)
	}
	report := readinessReport{Ready: true, SchemaVersion: readinessSchemaVersion}
	probe := func(name string, run func(context.Context) string) {
		reason := runReadinessProbe(r.Context(), run)
		report.Checks = append(report.Checks, readinessCheck{Name: name, OK: reason == "", Reason: reason})
		report.Ready = report.Ready && reason == ""
	}
	probe("database", func(ctx context.Context) string {
		if accounts == nil || accounts.DB == nil {
			return "not_configured"
		}
		if accounts.DB.PingContext(ctx) != nil {
			return "unreachable"
		}
		return ""
	})
	probe("redis", func(ctx context.Context) string {
		if core == nil || core.Redis == nil {
			return "not_configured"
		}
		if core.Redis.Ping(ctx).Err() != nil {
			return "unreachable"
		}
		return ""
	})
	if accounts != nil && accounts.DB != nil && accounts.Dialect == authcore.DialectPostgres {
		probe("schema", func(ctx context.Context) string {
			var version int
			if err := accounts.DB.QueryRowContext(ctx, "SELECT version_number FROM sys_version ORDER BY version_number DESC LIMIT 1").Scan(&version); err != nil {
				return "schema_unreadable"
			}
			if version != readinessSchemaVersion {
				return fmt.Sprintf("schema_mismatch:have=%d,want=%d", version, readinessSchemaVersion)
			}
			return ""
		})
	}
	status, msg := http.StatusOK, "success"
	if !report.Ready {
		status, msg = http.StatusServiceUnavailable, "not ready"
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": status, "message": msg, "data": report})
}

// Some Redis transports do not honor context deadlines on socket reads.
func runReadinessProbe(parent context.Context, run func(context.Context) string) string {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	done := make(chan string, 1)
	go func() {
		reason := "unreachable"
		defer func() {
			if recover() != nil {
				reason = "unreachable"
			}
			done <- reason
		}()
		reason = run(ctx)
	}()
	select {
	case reason := <-done:
		if ctx.Err() != nil {
			return "timeout"
		}
		return reason
	case <-ctx.Done():
		return "timeout"
	}
}
