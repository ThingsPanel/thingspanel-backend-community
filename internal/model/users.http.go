package model

import (
	"encoding/json"
	"time"
)

type CreateUserReq struct {
	AdditionalInfo  *json.RawMessage      `json:"additional_info" validate:"omitempty,max=10000"` // 附加信息
	Email           string                `json:"email"  validate:"required,email"`               // 邮箱
	Password        string                `json:"password" validate:"required,min=6,max=255"`     // 密码
	Name            *string               `json:"name" validate:"omitempty,min=2,max=50"`         // 姓名
	PhoneNumber     string                `json:"phone_number" validate:"required,max=50"`        // 手机号
	RoleIDs         []string              `json:"userRoles" validate:"omitempty"`                 // 角色ID
	Remark          *string               `json:"remark" validate:"omitempty,max=255"`            // 备注
	Organization    *string               `json:"organization" validate:"omitempty,max=200"`      // 用户所属组织机构名称
	Timezone        *string               `json:"timezone" validate:"omitempty,max=50"`           // 所在时区
	DefaultLanguage *string               `json:"default_language" validate:"omitempty,max=10"`   // 默认语言
	Address         *CreateUserAddressReq `json:"address" validate:"omitempty"`                   // 地址信息
}

type UserListReq struct {
	PageReq
	Email         *string `json:"email" form:"email" validate:"omitempty"`                                                                              // 邮箱
	PhoneNumber   *string `json:"phone_number" form:"phone_number" validate:"omitempty,max=50"`                                                         // 手机号
	Name          *string `json:"name" form:"name" validate:"omitempty,max=50"`                                                                         // 姓名
	Status        *string `json:"status" form:"status" validate:"omitempty,oneof=N F"`                                                                  // 用户状态 F-冻结 N-正常
	Organization  *string `json:"organization" form:"organization" validate:"omitempty,max=200"`                                                        // 组织机构名称
	ActivityScope *string `json:"activity_scope" form:"activity_scope" validate:"omitempty,oneof=today last_7_days last_30_days inactive_over_30_days"` // 租户活跃范围
	// 地址相关查询字段
	Country  *string `json:"country" form:"country" validate:"omitempty,max=50"`   // 国家
	Province *string `json:"province" form:"province" validate:"omitempty,max=50"` // 省份
	City     *string `json:"city" form:"city" validate:"omitempty,max=50"`         // 城市
}

const (
	TenantActivityScopeToday              = "today"
	TenantActivityScopeLast7Days          = "last_7_days"
	TenantActivityScopeLast30Days         = "last_30_days"
	TenantActivityScopeInactiveOver30Days = "inactive_over_30_days"
)

type TenantStatisticsRes struct {
	Summary TenantStatisticsSummaryRes `json:"summary"`
	Revisit TenantRevisitStatisticsRes `json:"revisit"`
	Trend   []TenantDailyGrowthRes     `json:"trend"`
}

type TenantStatisticsSummaryRes struct {
	Total              int64 `json:"total"`
	ActiveToday        int64 `json:"active_today"`
	ActiveLast7Days    int64 `json:"active_last_7_days"`
	ActiveLast30Days   int64 `json:"active_last_30_days"`
	InactiveOver30Days int64 `json:"inactive_over_30_days"`
}

type TenantRevisitStatisticsRes struct {
	Revisited    int64 `json:"revisited"`
	NotRevisited int64 `json:"not_revisited"`
}

type TenantDailyGrowthRes struct {
	Date            string `json:"date"`
	NewTotal        int64  `json:"new_total"`
	CumulativeTotal int64  `json:"cumulative_total"`
}

type UserSelectorReq struct {
	PageReq
	Name *string `json:"name" form:"name" validate:"omitempty,max=50"` // 用户名称（模糊匹配）
}

type UserSelectorItem struct {
	UserID   string `json:"user_id"`   // 用户ID
	Name     string `json:"name"`      // 用户姓名
	Email    string `json:"email"`     // 用户邮箱
	UserType string `json:"user_type"` // 用户类型：TENANT_ADMIN 或 TENANT_USER
}

type UpdateUserReq struct {
	ID              string                `json:"id" validate:"required,uuid"`                    // 主键ID
	AdditionalInfo  *string               `json:"additional_info" validate:"omitempty,max=10000"` // 附加信息
	Email           *string               `json:"email"  validate:"omitempty,email"`              // 邮箱
	Name            *string               `json:"name" validate:"omitempty,min=2,max=50"`         // 姓名
	PhoneNumber     *string               `json:"phone_number" validate:"omitempty,max=50"`       // 手机号
	Remark          *string               `json:"remark" validate:"omitempty,max=255"`            // 备注
	Status          *string               `json:"status" validate:"omitempty,oneof=N F"`          // 用户状态 F-冻结 N-正常
	Password        *string               `json:"password" validate:"omitempty,max=255"`          // 密码
	UpdatedAt       *time.Time            `json:"updated_at" validate:"omitempty"`                // 更新时间
	RoleIDs         []string              `json:"userRoles" validate:"omitempty"`                 // 角色ID
	Organization    *string               `json:"organization" validate:"omitempty,max=200"`      // 用户所属组织机构名称
	Timezone        *string               `json:"timezone" validate:"omitempty,max=50"`           // 所在时区
	DefaultLanguage *string               `json:"default_language" validate:"omitempty,max=10"`   // 默认语言
	Address         *UpdateUserAddressReq `json:"address" validate:"omitempty"`                   // 地址信息
}

type CreateUserAddressReq struct {
	Country         *string `json:"country" validate:"omitempty,max=50"`           // 国家
	Province        *string `json:"province" validate:"omitempty,max=50"`          // 省份
	City            *string `json:"city" validate:"omitempty,max=50"`              // 城市
	District        *string `json:"district" validate:"omitempty,max=50"`          // 区县
	Street          *string `json:"street" validate:"omitempty,max=100"`           // 街道/乡镇
	DetailedAddress *string `json:"detailed_address" validate:"omitempty,max=200"` // 详细地址
	PostalCode      *string `json:"postal_code" validate:"omitempty,max=10"`       // 邮政编码
	AddressLabel    *string `json:"address_label" validate:"omitempty,max=50"`     // 地址标签
	Longitude       *string `json:"longitude" validate:"omitempty,max=20"`         // 经度
	Latitude        *string `json:"latitude" validate:"omitempty,max=20"`          // 纬度
	AdditionalInfo  *string `json:"additional_info" validate:"omitempty,max=500"`  // 附加信息
}

type UpdateUserAddressReq struct {
	Country         *string `json:"country" validate:"omitempty,max=50"`           // 国家
	Province        *string `json:"province" validate:"omitempty,max=50"`          // 省份
	City            *string `json:"city" validate:"omitempty,max=50"`              // 城市
	District        *string `json:"district" validate:"omitempty,max=50"`          // 区县
	Street          *string `json:"street" validate:"omitempty,max=100"`           // 街道/乡镇
	DetailedAddress *string `json:"detailed_address" validate:"omitempty,max=200"` // 详细地址
	PostalCode      *string `json:"postal_code" validate:"omitempty,max=10"`       // 邮政编码
	AddressLabel    *string `json:"address_label" validate:"omitempty,max=50"`     // 地址标签
	Longitude       *string `json:"longitude" validate:"omitempty,max=20"`         // 经度
	Latitude        *string `json:"latitude" validate:"omitempty,max=20"`          // 纬度
	AdditionalInfo  *string `json:"additional_info" validate:"omitempty,max=500"`  // 附加信息
}
