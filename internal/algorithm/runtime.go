package algorithm

import (
	"database/sql"
	"encoding/json"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"sync"
	"sync/atomic"
	"time"
)

type sampleWindow struct {
	TenantID    string `gorm:"primaryKey;size:64"`
	DeviceID    string `gorm:"primaryKey;size:64"`
	AlgorithmID string `gorm:"primaryKey;size:64"`
	Revision    string `gorm:"size:36"`
	Samples     string `gorm:"type:text"`
}

func (sampleWindow) TableName() string { return "algorithm_windows" }

// An unconfigured installation should not add a query per telemetry message.
// A short negative cache also picks up changes made on another server.
type target struct{ TenantID, DeviceID string }
type activeSet struct {
	expires time.Time
	targets map[target]bool
}

var active atomic.Pointer[activeSet]
var refresh sync.Mutex

func enabled(db *gorm.DB, tenant, device string) (bool, error) {
	current := active.Load()
	if current == nil || time.Now().After(current.expires) {
		refresh.Lock()
		defer refresh.Unlock()
		current = active.Load()
		if current == nil || time.Now().After(current.expires) {
			var rows []target
			err := db.Raw(`SELECT tenant_id,scope_id AS device_id FROM algorithm_bindings WHERE scope='device' AND enabled
 UNION SELECT b.tenant_id,d.id AS device_id FROM algorithm_bindings b JOIN devices d ON d.tenant_id=b.tenant_id AND d.device_config_id=b.scope_id WHERE b.scope='template' AND b.enabled`).Scan(&rows).Error
			if err != nil {
				return false, err
			}
			current = &activeSet{time.Now().Add(10 * time.Second), make(map[target]bool, len(rows))}
			for _, r := range rows {
				current.targets[r] = true
			}
			active.Store(current)
		}
	}
	return current.targets[target{tenant, device}], nil
}
func invalidate() { refresh.Lock(); active.Store(nil); refresh.Unlock() }

var initialized atomic.Pointer[sql.DB]

func Initialize(db *gorm.DB) error {
	if err := db.AutoMigrate(&Installation{}, &Binding{}, &Run{}, &sampleWindow{}); err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	initialized.Store(pool)
	invalidate()
	return nil
}
func Process(db *gorm.DB, tenant, device string, values map[string]any) (map[string]float64, error) {
	if db == nil || tenant == "" || device == "" {
		return nil, nil
	}
	pool, err := db.DB()
	if err != nil || pool == nil || pool != initialized.Load() {
		return nil, nil
	}
	matched, err := enabled(db, tenant, device)
	if err != nil || !matched {
		return nil, err
	}
	result := map[string]float64{}
	err = db.Transaction(func(tx *gorm.DB) error {
		bindings, err := List(tx, tenant, "device", device)
		if err != nil {
			return err
		}
		for _, b := range bindings {
			raw, present := values[b.InputKey]
			if !present || !b.Enabled || !available(b.AlgorithmID) {
				continue
			}
			run := Run{TenantID: tenant, DeviceID: device, AlgorithmID: b.AlgorithmID, OutputKey: b.OutputKey}
			x, ok := raw.(float64)
			_, conflict := values[b.OutputKey]
			_, duplicate := result[b.OutputKey]
			switch {
			case !ok:
				run.Error = "输入点位不是数值"
			case conflict || duplicate:
				run.Error = ErrConflict.Error()
			default:
				xs, err := advance(tx, device, b, x)
				if err != nil {
					return err
				}
				if len(xs) < b.Window {
					continue
				}
				value, err := Evaluate(b.AlgorithmID, xs)
				if err != nil {
					run.Error = err.Error()
				} else {
					run.Value = &value
					result[b.OutputKey] = value
				}
			}
			if err := tx.Create(&run).Error; err != nil {
				return err
			}
			var old []Run
			if err := tx.Select("id").Where("tenant_id=? AND device_id=?", tenant, device).Order("id DESC").Offset(50).Limit(1).Find(&old).Error; err != nil {
				return err
			}
			if len(old) > 0 {
				if err := tx.Where("tenant_id=? AND device_id=? AND id<=?", tenant, device, old[0].ID).Delete(&Run{}).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
func advance(tx *gorm.DB, device string, b Binding, x float64) ([]float64, error) {
	row := sampleWindow{TenantID: b.TenantID, DeviceID: device, AlgorithmID: b.AlgorithmID, Samples: "[]"}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return nil, err
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error; err != nil {
		return nil, err
	}
	var xs []float64
	if row.Revision == b.Revision {
		if err := json.Unmarshal([]byte(row.Samples), &xs); err != nil {
			return nil, err
		}
	}
	xs = append(xs, x)
	if len(xs) > b.Window {
		xs = xs[len(xs)-b.Window:]
	}
	data, err := json.Marshal(xs)
	if err != nil {
		return nil, err
	}
	row.Revision = b.Revision
	row.Samples = string(data)
	return xs, tx.Save(&row).Error
}
