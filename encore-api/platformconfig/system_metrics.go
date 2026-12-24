package platformconfig

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/shirou/gopsutil/cpu"
	"github.com/shirou/gopsutil/disk"
	"github.com/shirou/gopsutil/process"
)

type systemPoint struct {
	Timestamp time.Time `json:"timestamp"`
	CPU       float64   `json:"cpu"`
	Memory    float64   `json:"memory"`
	Disk      float64   `json:"disk"`
}

type systemSamples struct {
	mu      sync.RWMutex
	latest  systemPoint
	history []systemPoint
	stop    context.CancelFunc
}

// Retain process-local history, as in the original monitor. Never manufacture
// samples for time before this instance started or when a probe failed.
func startSystemSamples() *systemSamples {
	ctx, cancel := context.WithCancel(context.Background())
	s := &systemSamples{stop: cancel}
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			if p, ok := measureSystem(ctx); ok {
				s.record(p)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return s
}

func measureSystem(ctx context.Context) (systemPoint, bool) {
	var pct float64
	proc, err := process.NewProcessWithContext(ctx, int32(os.Getpid()))
	if err == nil {
		pct, err = proc.PercentWithContext(ctx, time.Second)
	}
	// Keep the original system-wide CPU fallback for idle processes.
	if err != nil || pct <= 0 {
		all, e := cpu.PercentWithContext(ctx, time.Second, false)
		if e != nil || len(all) == 0 {
			return systemPoint{}, false
		}
		pct = all[0]
	}
	path := "/"
	if runtime.GOOS == "windows" {
		path = "C:\\"
	}
	usage, err := disk.UsageWithContext(ctx, path)
	if err != nil || usage.Total == 0 {
		return systemPoint{}, false
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	if mem.Sys == 0 {
		return systemPoint{}, false
	}
	return systemPoint{Timestamp: time.Now().UTC(), CPU: pct, Memory: float64(mem.Alloc) / float64(mem.Sys) * 100, Disk: usage.UsedPercent}, true
}

func (s *systemSamples) record(p systemPoint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.latest = p
	for len(s.history) > 0 && p.Timestamp.Sub(s.history[0].Timestamp) >= 24*time.Hour {
		s.history = s.history[1:]
	}
	if n := len(s.history); n == 0 || p.Timestamp.Sub(s.history[n-1].Timestamp) >= 5*time.Minute {
		s.history = append(s.history, p)
	}
}

func metricsWindow(raw string) time.Duration {
	hours := 24
	if _, err := fmt.Sscanf(raw, "%d", &hours); err != nil {
		hours = 24
	}
	return time.Duration(min(72, max(1, hours))) * time.Hour
}

func (s *systemSamples) snapshot(now time.Time, window time.Duration) (any, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if window == 0 {
		p := s.latest
		if p.Timestamp.IsZero() || now.Sub(p.Timestamp) > 45*time.Second {
			return nil, false
		}
		return map[string]any{"timestamp": p.Timestamp, "cpu_usage": p.CPU, "memory_usage": p.Memory, "disk_usage": p.Disk}, true
	}
	result := []systemPoint{}
	cutoff := now.Add(-min(window, 24*time.Hour))
	for _, p := range s.history {
		if p.Timestamp.After(cutoff) {
			result = append(result, p)
		}
	}
	return result, true
}

func (s *Service) serveSystemMetrics(w http.ResponseWriter, r *http.Request, resource string, window time.Duration) {
	d, ok := s.pageIdentity(w, r, resource)
	if !ok {
		return
	}
	if d.Roles[0] != "SYS_ADMIN" || d.Delegated {
		http.Error(w, "forbidden", 403)
		return
	}
	if s.metrics == nil {
		http.Error(w, "metrics unavailable", 503)
		return
	}
	result, ok := s.metrics.snapshot(time.Now(), window)
	if !ok {
		http.Error(w, "metrics unavailable", 503)
		return
	}
	writePlatformJSON(w, 200, map[string]any{"code": 200, "message": "success", "data": result})
}

//encore:api auth raw sensitive method=GET path=/api/v1/system/metrics/current
func (s *Service) SystemMetricsCurrent(w http.ResponseWriter, r *http.Request) {
	s.serveSystemMetrics(w, r, "api/v1/system/metrics/current", 0)
}

//encore:api auth raw sensitive method=GET path=/api/v1/system/metrics/history
func (s *Service) SystemMetricsHistory(w http.ResponseWriter, r *http.Request) {
	s.serveSystemMetrics(w, r, "api/v1/system/metrics/history", metricsWindow(r.URL.Query().Get("hours")))
}
