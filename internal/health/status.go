package health

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/shirou/gopsutil/disk"
	"gorm.io/gorm"
)

const (
	OK       = "ok"
	Warning  = "warning"
	Critical = "critical"
	Unknown  = "unknown"
	Interval = 30 * time.Second
)

type Item struct {
	Key    string `json:"key"`
	Status string `json:"status"`
	Reason string `json:"reason"`
	Value  *int64 `json:"value,omitempty"`
	Unit   string `json:"unit,omitempty"`
}

func item(key, status, reason string) Item       { return Item{Key: key, Status: status, Reason: reason} }
func (i Item) measure(n int64, unit string) Item { i.Value = &n; i.Unit = unit; return i }

type Snapshot struct {
	Status    string    `json:"status"`
	CheckedAt time.Time `json:"checked_at"`
	Checks    []Item    `json:"checks"`
	History   []Item    `json:"history,omitempty"`
}

var latest atomic.Pointer[Snapshot]

func Current(now time.Time) Snapshot {
	s := latest.Load()
	if s == nil || now.Sub(s.CheckedAt) > 2*Interval {
		return Snapshot{Status: Unknown, Checks: []Item{item("monitor", Unknown, "尚无有效采样，请稍后刷新")}}
	}
	return *s
}

func summarize(checks []Item) Snapshot {
	rank := map[string]int{OK: 0, Unknown: 1, Warning: 2, Critical: 3}
	s := Snapshot{Status: OK, CheckedAt: time.Now().UTC(), Checks: checks}
	for _, c := range checks {
		if rank[c.Status] > rank[s.Status] {
			s.Status = c.Status
		}
	}
	return s
}

func encore(ctx context.Context, base string) Item {
	if base == "" {
		return item("encore", Unknown, "未配置自动化服务地址")
	}
	fail := item("encore", Critical, "自动化服务或其数据库不可用")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/v1/health", nil)
	if err != nil {
		return fail
	}
	client := http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return fail
	}
	defer resp.Body.Close()
	var body struct{ Status, Database string }
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(data) > 4096 || resp.StatusCode != 200 || json.Unmarshal(data, &body) != nil || body.Status != "ok" || body.Database != "ok" {
		return fail
	}
	return item("encore", OK, "自动化服务及数据库可用")
}

func storage(used float64) Item {
	status, reason := OK, "后端所在文件系统使用率"
	if used >= 95 {
		status, reason = Critical, "磁盘接近写满，请立即释放空间"
	} else if used >= 85 {
		status, reason = Warning, "磁盘空间不足，请检查容量"
	}
	return item("disk", status, reason).measure(int64(used), "%")
}

const recentFailureWindow = 15 * time.Minute

func queue(ctx context.Context, db *gorm.DB, key string, now time.Time) (Item, *Item) {
	// Failures age from the terminal transition, pending work from arrival.
	terminal := "COALESCE(processed_at, created_at)"
	table := "broker_ingress_receipts"
	filter := "state IN ('pending','dead')"
	if key == "effects" {
		table = "broker_ingress_effects"
		terminal = "updated_at"
		filter = "effect_kind='automation' AND state IN ('pending','dispatching','failed','unknown')"
	}
	unavailable := item(key, Unknown, "无法读取队列，请检查数据库与接入配置")
	if db == nil {
		return unavailable, nil
	}
	var rows []struct {
		State  string
		N      int64
		Recent int64
		Oldest time.Time
	}
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	if err := db.WithContext(ctx).Table(table).Select("state, count(*) AS n, min(created_at) AS oldest, count(CASE WHEN "+terminal+" >= ? THEN 1 END) AS recent", now.Add(-recentFailureWindow)).Where(filter).Group("state").Scan(&rows).Error; err != nil {
		return unavailable, nil
	}
	var pending, failed, historical int64
	var age time.Duration
	for _, r := range rows {
		if r.State == "pending" || r.State == "dispatching" {
			pending += r.N
			age = max(age, now.Sub(r.Oldest))
		} else {
			failed += r.Recent
			historical += r.N - r.Recent
		}
	}
	var history *Item
	if historical > 0 {
		h := item(key, Warning, "历史失败或结果不明的记录，需核对").measure(historical, "条")
		history = &h
	}
	if age >= 2*time.Minute {
		return item(key, Critical, "最早未完成消息已等待至少两分钟").measure(int64(age.Seconds()), "秒"), history
	}
	if failed > 0 {
		severity := Warning
		if failed >= 3 {
			severity = Critical
		}
		return item(key, severity, "近 15 分钟失败或结果不明的记录").measure(failed, "条"), history
	}
	if age >= 30*time.Second || pending >= 1000 {
		return item(key, Warning, "消息积压，请检查消费速度").measure(pending, "条"), history
	}
	return item(key, OK, "当前待处理消息").measure(pending, "条"), history
}

type Monitor struct {
	Readiness func(context.Context) Report
	MQTT      func() bool
	DB        *gorm.DB
	Reliable  bool
	EncoreURL string
	Canary    Canary
	OnChange  func(Item)
}

var progress atomic.Int64

func MarkProgress() { progress.Store(time.Now().Unix()) }
func (m Monitor) sample(ctx context.Context) (result Snapshot) {
	// A failed optional observer must not bring down the application.
	defer func() {
		if recover() != nil {
			result = summarize([]Item{item("monitor", Critical, "健康采样失败")})
		}
	}()
	var checks, history []Item
	for _, c := range m.Readiness(ctx).Checks {
		i := item(c.Name, OK, "检查通过")
		if !c.OK {
			i = item(c.Name, Critical, "连接失败或检查超时")
			if c.Name == "schema" {
				i.Reason = "无法核对数据库版本或版本不匹配"
			}
		}
		checks = append(checks, i)
	}
	mqtt := item("mqtt", OK, "消息连接已建立")
	if !m.MQTT() {
		mqtt = item("mqtt", Critical, "消息连接已断开或订阅失败")
	}
	checks = append(checks, mqtt, encore(ctx, m.EncoreURL))
	if m.Reliable {
		worker := item("worker", OK, "消费循环正常")
		if time.Since(time.Unix(progress.Load(), 0)) > 30*time.Second {
			worker = item("worker", Critical, "消费暂停或超过 30 秒没有进展")
		}
		checks = append(checks, worker)
		now := time.Now()
		for _, key := range []string{"ingress", "effects"} {
			current, past := queue(ctx, m.DB, key, now)
			checks = append(checks, current)
			if past != nil {
				history = append(history, *past)
			}
		}
	} else {
		checks = append(checks, item("ingress", Unknown, "未启用可靠消息接入"))
	}
	d := item("disk", Unknown, "无法读取后端磁盘容量")
	if usage, err := disk.UsageWithContext(ctx, "."); err == nil && usage.Total > 0 {
		d = storage(usage.UsedPercent)
	}
	checks = append(checks, d)
	if m.Canary.Enabled {
		checks = append(checks, m.Canary.Check(ctx, m.DB))
	}
	result = summarize(checks)
	result.History = history
	return result
}

// Run serializes probes. Readers never start I/O or wait for a slow dependency.
func (m Monitor) Run(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	previous := map[string]string{}
	for ctx.Err() == nil {
		cycle, cancel := context.WithTimeout(ctx, 18*time.Second)
		s := m.sample(cycle)
		cancel()
		if ctx.Err() != nil {
			return
		}
		latest.Store(&s)
		for _, c := range s.Checks {
			if previous[c.Key] != c.Status && m.OnChange != nil {
				m.OnChange(c)
			}
			previous[c.Key] = c.Status
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
