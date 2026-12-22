// Package functiondisplay keeps presentation metadata separate from legacy flag values.
package functiondisplay

import (
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Display struct {
	FunctionName string `json:"-"`
	Module       string `json:"module"`
	GroupKey     string `json:"group_key"`
	GroupTitle   string `json:"group_title"`
	GroupTitleEn string `json:"group_title_en"`
	Title        string `json:"title"`
	TitleEn      string `json:"title_en"`
	HelpText     string `json:"help_text"`
	HelpTextEn   string `json:"help_text_en"`
	SortOrder    int    `json:"sort_order"`
	Visible      bool   `json:"visible"`
	Editable     bool   `json:"editable"`
}

const table = "sys_function_display"

var ErrReadOnly = errors.New("function is not editable")

// Determine schema availability without swallowing permission or connection
// errors. During a rolling update the original five-column table still works.
func installed(db *gorm.DB) (bool, error) {
	var present bool
	var stmt string
	switch db.Dialector.Name() {
	case "postgres":
		stmt = "SELECT to_regclass('sys_function_display') IS NOT NULL"
	case "mysql":
		stmt = "SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='sys_function_display')"
	case "sqlite":
		stmt = "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='sys_function_display')"
	default:
		return false, errors.New("unsupported database")
	}
	err := db.Raw(stmt).Scan(&present).Error
	return present, err
}

func Load(db *gorm.DB) (map[string]*Display, error) {
	if ok, err := installed(db); err != nil || !ok {
		return nil, err
	}
	var rows []Display
	if err := db.Table(table).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]*Display, len(rows))
	for i := range rows {
		out[rows[i].FunctionName] = &rows[i]
	}
	return out, nil
}

// Toggle preserves the old PUT contract. Unregistered legacy flags retain their
// original admin-only API behavior; registered flags also enforce display policy.
func Toggle(db *gorm.DB, id string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var flag struct {
			Name       string
			EnableFlag string
		}
		if err := tx.Table("sys_function").Select("name, enable_flag").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&flag).Error; err != nil {
			return err
		}
		ok, err := installed(tx)
		if err != nil {
			return err
		}
		if ok {
			var d Display
			err := tx.Table(table).Where("function_name = ?", flag.Name).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&d).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err == nil && (!d.Visible || !d.Editable) {
				return ErrReadOnly
			}
		}
		next := "enable"
		if flag.EnableFlag == "enable" {
			next = "disable"
		}
		return tx.Table("sys_function").Where("id = ?", id).Update("enable_flag", next).Error
	})
}
