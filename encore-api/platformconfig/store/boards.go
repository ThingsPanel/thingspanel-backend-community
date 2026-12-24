package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Board struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Config      *string   `json:"config"`
	TenantID    string    `json:"tenant_id"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	HomeFlag    string    `json:"home_flag"`
	Description *string   `json:"description"`
	Remark      *string   `json:"remark"`
	MenuFlag    *string   `json:"menu_flag"`
	VisType     *string   `json:"vis_type"`
}

var ErrExistingHome = errors.New("home board exists")

type BoardPage struct {
	Total int64   `json:"total"`
	List  []Board `json:"list"`
}

func (s *LoginStore) Boards(ctx context.Context, tenant, name, home, vis string, page, size int) (BoardPage, error) {
	var out BoardPage
	if tenant == "" || page < 1 || size < 1 || size > 1000 || page > int(^uint(0)>>1)/size {
		return out, gorm.ErrInvalidData
	}
	q := s.db.WithContext(ctx).Model(&Board{}).Where("tenant_id = ?", tenant)
	if name != "" {
		q = q.Where("name LIKE ?", "%"+name+"%")
	}
	if home != "" {
		q = q.Where("home_flag = ?", home)
	}
	if vis != "" {
		q = q.Where("vis_type = ?", vis)
	}
	if err := q.Count(&out.Total).Error; err != nil {
		return out, err
	}
	err := q.Omit("Config").Order("created_at DESC,id").Limit(size).Offset((page - 1) * size).Find(&out.List).Error
	return out, err
}

func (s *LoginStore) Board(ctx context.Context, tenant, id string, remove bool) (*Board, error) {
	if tenant == "" || id == "" {
		return nil, gorm.ErrInvalidData
	}
	q := s.db.WithContext(ctx).Where("tenant_id = ? AND id = ?", tenant, id)
	if remove {
		return nil, q.Delete(&Board{}).Error
	}
	var row Board
	err := q.Take(&row).Error
	return &row, err
}

func (s *LoginStore) SaveBoard(ctx context.Context, tenant string, b Board, post bool) (Board, error) {
	create := post || b.ID == ""
	tooLong := func(v *string, n int) bool { return v != nil && len([]rune(*v)) > n }
	if tenant == "" || create && b.Name == "" || post && b.HomeFlag == "" || len([]rune(b.Name)) > 255 || len(b.ID) > 36 || tooLong(b.Description, 500) || tooLong(b.Remark, 255) || tooLong(b.VisType, 50) || tooLong(b.MenuFlag, 2) || b.Config != nil && !json.Valid([]byte(*b.Config)) || b.HomeFlag != "" && b.HomeFlag != "Y" && b.HomeFlag != "N" {
		return Board{}, gorm.ErrInvalidData
	}
	b.TenantID = tenant
	b.CreatedAt = time.Time{}
	b.UpdatedAt = time.Now().UTC()
	if create {
		b.ID = uuid.NewString()
		if b.HomeFlag == "" {
			b.HomeFlag = "N"
		}
		if b.Config == nil {
			v := "{}"
			b.Config = &v
		}
	}
	var saved Board
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if b.HomeFlag == "Y" {
			// Lock a stable tenant row even when there is no current home.
			var owner struct{ ID string }
			if err := tx.Table("users").Select("id").Where("tenant_id = ? AND authority = ?", tenant, "TENANT_ADMIN").Order("id").Clauses(clause.Locking{Strength: "UPDATE"}).Take(&owner).Error; err != nil {
				return err
			}
			homes := tx.Model(&Board{}).Where("tenant_id = ? AND home_flag = 'Y' AND id <> ?", tenant, b.ID)
			if create && !post {
				var n int64
				if err := homes.Count(&n).Error; err != nil {
					return err
				}
				if n > 0 {
					return ErrExistingHome
				}
			} else if err := homes.Update("home_flag", "N").Error; err != nil {
				return err
			}
		}
		if create {
			if err := tx.Create(&b).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Model(&Board{}).Where("tenant_id = ? AND id = ?", tenant, b.ID).Omit("TenantID", "ID", "CreatedAt").Updates(&b).Error; err != nil {
				return err
			}
		}
		return tx.Where("tenant_id = ? AND id = ?", tenant, b.ID).Take(&saved).Error
	})
	return saved, err
}
