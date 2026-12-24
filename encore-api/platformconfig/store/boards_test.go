package store

import (
	"context"
	"errors"
	"gorm.io/gorm"
	"testing"
)

func TestBoardTenantAndRollback(t *testing.T) {
	_, db := postgresFixture(t)
	s, err := NewLoginStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE TABLE users(id text,tenant_id text,authority text);
 INSERT INTO users VALUES('u','t','TENANT_ADMIN'),('v','b','TENANT_ADMIN');
 CREATE TABLE boards(id text PRIMARY KEY,tenant_id text,name text,config jsonb,description text,remark text,menu_flag text,home_flag text,vis_type text,created_at timestamp,updated_at timestamp)`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	home := Board{Name: "one", HomeFlag: "Y", TenantID: "b"}
	a, err := s.SaveBoard(ctx, "t", home, true)
	if err != nil || a.TenantID != "t" {
		t.Fatal(a, err)
	}
	if _, err = s.SaveBoard(ctx, "t", home, false); !errors.Is(err, ErrExistingHome) {
		t.Fatal(err)
	}
	b, err := s.SaveBoard(ctx, "b", home, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveBoard(ctx, "t", b, false); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal(err)
	}
	if _, err = s.Board(ctx, "b", a.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Board(ctx, "b", a.ID, false); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal(err)
	}
	got, err := s.Board(ctx, "t", a.ID, false)
	if err != nil || got.HomeFlag != "Y" {
		t.Fatal(got, err)
	}
	second, err := s.SaveBoard(ctx, "t", home, true)
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.Boards(ctx, "t", "one", "Y", "", 1, 10)
	if err != nil || list.Total != 1 || len(list.List) != 1 || list.List[0].ID != second.ID || list.List[0].Config != nil {
		t.Fatal(list, err)
	}
	if _, err = s.Board(ctx, "t", a.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Board(ctx, "t", a.ID, false); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal(err)
	}
}
