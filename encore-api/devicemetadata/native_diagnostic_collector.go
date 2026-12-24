package devicemetadata

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"encore.app/l1-access/authn"
	"github.com/google/uuid"
)

// The collector retains only a bounded device-local list, not a time series.
// Raw errors may contain payloads or transport details. Only return known
// stage classifications, never the error text or arbitrary Redis fields.
var collectorStages = map[string]struct{ stage, code, message string }{
	"uplink/adapter":   {"ingestion", "UPLINK_FORMAT_FAILED", "上行消息格式校验失败"},
	"uplink/processor": {"ingestion", "UPLINK_PROCESSING_FAILED", "上行数据解码或处理失败"},
	"uplink/storage":   {"storage", "STORAGE_WRITE_FAILED", "上行数据写入存储失败"},
	"downlink/encode":  {"command", "DOWNLINK_ENCODING_FAILED", "下行消息编码失败"},
	"downlink/publish": {"command", "DOWNLINK_PUBLISH_FAILED", "下行消息发布未确认成功"},
}

const collectorReadLimit = 500

func mergeCollectorFailures(d *NativeDeviceDiagnostic, q nativeDiagnosticsQuery, rows []string) {
	if len(rows) > collectorReadLimit {
		d.RecentFailuresTruncated = true
		rows = rows[:collectorReadLimit]
	}
	for _, raw := range rows {
		var record struct {
			Timestamp        time.Time
			Direction, Stage string
		}
		if json.Unmarshal([]byte(raw), &record) != nil || record.Timestamp.Before(q.from) || !record.Timestamp.Before(q.to) {
			continue
		}
		kind, ok := collectorStages[record.Direction+"/"+record.Stage]
		if !ok {
			continue
		}
		id := uuid.NewSHA1(uuid.NameSpaceOID, []byte(d.DeviceID+"/"+record.Timestamp.UTC().Format(time.RFC3339Nano)+"/"+kind.code))
		d.RecentFailures = append(d.RecentFailures, NativeDiagnosticFailure{ID: id.String(), Timestamp: rfc3339Millis(record.Timestamp), Direction: record.Direction, Stage: kind.stage, Code: kind.code, Message: kind.message})
	}
	slices.SortStableFunc(d.RecentFailures, func(a, b NativeDiagnosticFailure) int { return strings.Compare(b.Timestamp, a.Timestamp) })
	if len(d.RecentFailures) > q.limit {
		d.RecentFailuresTruncated = true
		d.RecentFailures = d.RecentFailures[:q.limit]
	}
}

func appendCollectorDiagnostics(ctx context.Context, identity nativeDeviceReadIdentity, q nativeDiagnosticsQuery, d *NativeDeviceDiagnostic) {
	actor := authn.CurrentData()
	if actor == nil || actor.Delegated || (!slices.Contains(actor.Roles, "TENANT_ADMIN") && !slices.Contains(actor.Roles, "SYS_ADMIN")) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	external, err := loadRuntimeDeviceID(ctx, identity, d.DeviceID)
	if err == nil {
		store, e := ownedDebugStore(ctx, identity.tenantID, external)
		if e == nil {
			rows, e := store.LRange(ctx, "device:"+external+":diagnostics:failures", 0, collectorReadLimit).Result()
			if e == nil {
				mergeCollectorFailures(d, q, rows)
				return
			}
		}
	}
	d.Checks = append(d.Checks, NativeDiagnosticCheck{Stage: "ingestion", State: "unknown", Code: "COLLECTOR_FAILURES_UNAVAILABLE", Message: "采集器失败记录暂不可用"})
}
