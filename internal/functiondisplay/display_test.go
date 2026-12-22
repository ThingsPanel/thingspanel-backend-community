package functiondisplay

import (
	"errors"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	componentsql "project/sql"
)

func TestLegacyUpgradeAndPolicy(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	exec := func(sql string) {
		t.Helper()
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE sys_function(id text primary key,name text,enable_flag text,description text,remark text)")
	exec("INSERT INTO sys_function VALUES ('reg','enable_reg','enable',NULL,NULL)")
	if m, err := Load(db); err != nil || m != nil {
		t.Fatal(m, err)
	}
	if err := Toggle(db, "reg"); err != nil {
		t.Fatal(err)
	}
	files, err := componentsql.AuthMigrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.FileName != "auth/004_function_display.sql" {
			continue
		}
		exec(string(f.Contents))
		exec("UPDATE sys_function_display SET title='Custom title',editable=false WHERE function_name='enable_reg'")
		exec(string(f.Contents))
	}
	m, err := Load(db)
	if err != nil || len(m) != 4 || m["enable_reg"].Title != "Custom title" || m["use_captcha"].Visible {
		t.Fatal(m, err)
	}
	if !errors.Is(Toggle(db, "reg"), ErrReadOnly) {
		t.Fatal("read-only write accepted")
	}
	exec("INSERT INTO sys_function VALUES ('other','extra','disable','test',NULL)")
	exec("INSERT INTO sys_function_display (function_name,module,group_key,group_title,title,visible,editable) VALUES('extra','authentication','new','New','New option',false,true)")
	if !errors.Is(Toggle(db, "other"), ErrReadOnly) {
		t.Fatal("hidden write accepted")
	}
	exec("UPDATE sys_function_display SET visible=true WHERE function_name='extra'")
	if err := Toggle(db, "other"); err != nil {
		t.Fatal(err)
	}
	var enabled []string
	if err := db.Table("sys_function").Where("enable_flag='enable'").Pluck("name", &enabled).Error; err != nil || len(enabled) != 1 || enabled[0] != "extra" {
		t.Fatal(enabled, err)
	}
}
