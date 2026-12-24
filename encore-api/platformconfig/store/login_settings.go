package store

import (
	"context"
	"database/sql"
	"encore.app/platformconfig/store/functiondisplay"
	"time"

	"github.com/ThingsPanel/thingspanel-backend-community/pkg/relational"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// LoginStore shares the verified Community primary. Never log credential queries.
type LoginStore struct{ db *gorm.DB }

func NewLoginStore(pool *sql.DB) (*LoginStore, error) {
	db, err := relational.Adopt(relational.Postgres, pool, relational.PoolOptions{
		MaxOpenConns: 8, MaxIdleConns: 4, ConnMaxLifetime: 5 * time.Minute, LogLevel: int(logger.Silent),
	})
	if err != nil {
		return nil, err
	}
	return &LoginStore{db: db}, nil
}

// Explicit columns keep future internal settings out of the public login page.
type Logo struct {
	ID         string  `json:"id"`
	SystemName string  `json:"system_name"`
	Cache      string  `json:"logo_cache"`
	Background string  `json:"logo_background"`
	Loading    string  `json:"logo_loading"`
	Home       string  `json:"home_background"`
	Remark     *string `json:"remark"`
}

type Function struct {
	Display     *functiondisplay.Display `json:"display,omitempty" gorm:"-"`
	ID          string                   `json:"id"`
	Name        string                   `json:"name"`
	Flag        string                   `json:"enable_flag"`
	Description *string                  `json:"description"`
	Remark      *string                  `json:"remark"`
}

func (s *LoginStore) Logos(ctx context.Context) ([]Logo, error) {
	var rows []Logo
	err := s.db.WithContext(ctx).Table("logo").
		Select("id, system_name, logo_cache AS cache, logo_background AS background, logo_loading AS loading, home_background AS home, remark").
		Find(&rows).Error
	return rows, err
}

func (s *LoginStore) Functions(ctx context.Context) ([]Function, error) {
	var rows []Function
	err := s.db.WithContext(ctx).Table("sys_function").
		Select("id, name, enable_flag AS flag, description, remark").
		Order("id DESC").Find(&rows).Error
	return rows, err
}

func (s *LoginStore) AttachDisplay(ctx context.Context, rows []Function) error {
	displays, err := functiondisplay.Load(s.db.WithContext(ctx))
	if err != nil {
		return err
	}
	for i := range rows {
		rows[i].Display = displays[rows[i].Name]
	}
	return nil
}

func (s *LoginStore) Toggle(ctx context.Context, id string) error {
	return functiondisplay.Toggle(s.db.WithContext(ctx), id)
}

type LogoPatch struct {
	ID         string  `json:"id"`
	SystemName *string `json:"system_name"`
	Cache      *string `json:"logo_cache"`
	Background *string `json:"logo_background"`
	Loading    *string `json:"logo_loading"`
	Home       *string `json:"home_background"`
	Remark     *string `json:"remark"`
}

func (s *LoginStore) UpdateLogo(ctx context.Context, p LogoPatch) error {
	values := map[string]any{}
	for k, v := range map[string]*string{"system_name": p.SystemName, "logo_cache": p.Cache, "logo_background": p.Background, "logo_loading": p.Loading, "home_background": p.Home, "remark": p.Remark} {
		if v == nil {
			continue
		}
		limit := 255
		if k == "system_name" {
			limit = 99
		}
		if len([]rune(*v)) > limit {
			return gorm.ErrInvalidData
		}
		values[k] = *v
	}
	if p.ID == "" || len([]rune(p.ID)) > 36 || len(values) == 0 {
		return gorm.ErrInvalidData
	}
	result := s.db.WithContext(ctx).Table("logo").Where("id = ?", p.ID).Updates(values)
	if result.Error == nil && result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}
