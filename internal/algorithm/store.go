package algorithm

import (
	"errors"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"regexp"
	"strings"
	"time"
)

type Installation struct {
	TenantID    string `gorm:"primaryKey;size:64"`
	AlgorithmID string `gorm:"primaryKey;size:64" json:"algorithm_id"`
}

func (Installation) TableName() string { return "algorithm_installs" }

type Binding struct {
	TenantID    string `gorm:"primaryKey;size:64" json:"-"`
	Scope       string `gorm:"primaryKey;size:16" json:"scope" form:"scope"`
	ScopeID     string `gorm:"primaryKey;size:64" json:"scope_id" form:"scope_id"`
	AlgorithmID string `gorm:"primaryKey;size:64" json:"algorithm_id"`
	InputKey    string `gorm:"size:128" json:"input_key"`
	OutputKey   string `gorm:"size:128" json:"output_key"`
	Window      int    `gorm:"column:sample_count" json:"window"`
	Enabled     bool   `json:"enabled"`
	Revision    string `gorm:"size:36" json:"-"`
	Inherited   bool   `gorm:"-" json:"inherited"`
	HasTemplate bool   `gorm:"-" json:"has_template"`
}

func (Binding) TableName() string { return "algorithm_bindings" }

type Run struct {
	ID          uint64    `gorm:"primaryKey" json:"-"`
	TenantID    string    `gorm:"index:idx_alg_runs;size:64" json:"-"`
	DeviceID    string    `gorm:"index:idx_alg_runs;size:64" json:"-"`
	AlgorithmID string    `gorm:"size:64" json:"algorithm_id"`
	OutputKey   string    `gorm:"size:128" json:"output_key"`
	CreatedAt   time.Time `json:"created_at"`
	Value       *float64  `json:"value,omitempty"`
	Error       string    `json:"error,omitempty"`
}

func (Run) TableName() string { return "algorithm_runs" }

var ErrScope = errors.New("设备或模板不存在")
var ErrBinding = errors.New("算法、点位或窗口参数无效")
var ErrConflict = errors.New("输出点位已被其他算法占用")
var ErrInUse = errors.New("请先移除设备和模板上的算法配置")
var ErrMissing = errors.New("请先安装该算法")

func CatalogFor(db *gorm.DB, tenant string) ([]Algorithm, error) {
	var rows []Installation
	if err := db.Where("tenant_id=?", tenant).Find(&rows).Error; err != nil {
		return nil, err
	}
	all := Catalog()
	for i := range all {
		for _, r := range rows {
			if r.AlgorithmID == all[i].ID {
				all[i].Installed = true
			}
		}
	}
	return all, nil
}
func available(id string) bool {
	for _, a := range Catalog() {
		if a.ID == id && !a.Enterprise {
			return true
		}
	}
	return false
}

func Install(db *gorm.DB, tenant, id string, remove bool) error {
	if !available(id) {
		return ErrBinding
	}
	row := Installation{tenant, id}
	if !remove {
		return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := lockInstall(tx, tenant, id); err != nil {
			return err
		}
		// Removed devices/templates can no longer be edited from the UI.
		// Discard only their stale bindings as part of a successful uninstall.
		for scope, table := range map[string]string{"device": "devices", "template": "device_configs"} {
			owners := tx.Table(table).Select("id").Where("tenant_id=?", tenant)
			if err := tx.Where("tenant_id=? AND algorithm_id=? AND scope=? AND scope_id NOT IN (?)", tenant, id, scope, owners).Delete(&Binding{}).Error; err != nil {
				return err
			}
		}
		var count int64
		if err := tx.Model(&Binding{}).Where("tenant_id=? AND algorithm_id=?", tenant, id).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrInUse
		}
		if err := tx.Where("tenant_id=? AND algorithm_id=?", tenant, id).Delete(&sampleWindow{}).Error; err != nil {
			return err
		}
		return tx.Delete(&row).Error
	})
}
func lockInstall(tx *gorm.DB, tenant, id string) error {
	var row Installation
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id=? AND algorithm_id=?", tenant, id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrMissing
	}
	return err
}

func owner(db *gorm.DB, tenant, scope, id string) (string, error) {
	if id == "" || len(id) > 64 {
		return "", ErrScope
	}
	var target struct {
		ID             string
		DeviceConfigID *string
	}
	q := db.Where("tenant_id=? AND id=?", tenant, id)
	switch scope {
	case "device":
		q = q.Table("devices").Select("id,device_config_id")
	case "template":
		q = q.Table("device_configs").Select("id")
	default:
		return "", ErrScope
	}
	err := q.Take(&target).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", ErrScope
	}
	if err != nil {
		return "", err
	}
	if target.DeviceConfigID != nil {
		return *target.DeviceConfigID, nil
	}
	return "", nil
}
func List(db *gorm.DB, tenant, scope, id string) ([]Binding, error) {
	parent, err := owner(db, tenant, scope, id)
	if err != nil {
		return nil, err
	}
	var rows []Binding
	q := db.Where("scope=? AND scope_id=?", scope, id)
	if parent != "" {
		q = q.Or("scope='template' AND scope_id=?", parent)
	}
	if err = db.Where("tenant_id=?", tenant).Where(q).Find(&rows).Error; err != nil {
		return nil, err
	}
	byID := map[string]Binding{}
	for _, b := range rows {
		if b.Scope == "template" && scope == "device" {
			b.Inherited = true
			b.HasTemplate = true
			byID[b.AlgorithmID] = b
		}
	}
	for _, b := range rows {
		if b.Scope == scope {
			b.HasTemplate = byID[b.AlgorithmID].Inherited
			byID[b.AlgorithmID] = b
		}
	}
	out := []Binding{}
	for _, a := range Catalog() {
		if b, ok := byID[a.ID]; ok {
			out = append(out, b)
		}
	}
	return out, nil
}

var key = regexp.MustCompile("^[a-zA-Z0-9_.:-]{1,128}$")

func Save(db *gorm.DB, b Binding, remove bool) error {
	defer invalidate()
	if !available(b.AlgorithmID) {
		return ErrBinding
	}
	if !remove && (!key.MatchString(b.InputKey) || strings.HasPrefix(b.InputKey, "algo_") || !key.MatchString(b.OutputKey) || !strings.HasPrefix(b.OutputKey, "algo_") || len(b.OutputKey) <= 5 || b.Window < 3 || b.Window > 100) {
		return ErrBinding
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := lockInstall(tx, b.TenantID, b.AlgorithmID); err != nil {
			return err
		}
		existing, err := List(tx, b.TenantID, b.Scope, b.ScopeID)
		if err != nil {
			return err
		}
		if remove {
			return tx.Where("tenant_id=? AND scope=? AND scope_id=? AND algorithm_id=?", b.TenantID, b.Scope, b.ScopeID, b.AlgorithmID).Delete(&Binding{}).Error
		}
		for _, other := range existing {
			if other.AlgorithmID != b.AlgorithmID && other.OutputKey == b.OutputKey {
				return ErrConflict
			}
		}
		if b.Scope == "template" {
			devices := tx.Table("devices").Select("id").Where("tenant_id=? AND device_config_id=?", b.TenantID, b.ScopeID)
			var conflicts int64
			if err := tx.Model(&Binding{}).Where("tenant_id=? AND scope='device' AND scope_id IN (?) AND output_key=? AND algorithm_id<>?", b.TenantID, devices, b.OutputKey, b.AlgorithmID).Count(&conflicts).Error; err != nil {
				return err
			}
			if conflicts != 0 {
				return ErrConflict
			}
		}
		b.Revision = uuid.NewString()
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&b).Error
	})
}
func Logs(db *gorm.DB, tenant, device string) ([]Run, error) {
	if _, err := owner(db, tenant, "device", device); err != nil {
		return nil, err
	}
	var out []Run
	err := db.Where("tenant_id=? AND device_id=?", tenant, device).Order("id DESC").Limit(50).Find(&out).Error
	return out, err
}
