package model

import (
	"encoding/json"
	"time"
)

type CreateDeviceTemplateReq struct {
	Name        string  `json:"name" validate:"required,max=255"`
	Author      *string `json:"author" validate:"omitempty,max=99"`
	Version     *string `json:"version" validate:"omitempty,max=36"`
	Description *string `json:"description" validate:"omitempty,max=500"`
	Remark      *string `json:"remark" validate:"omitempty,max=255"`
	Path        *string `json:"path" validate:"omitempty,max=255"`
	Label       *string `json:"label" validate:"omitempty,max=255"`
	Brand       *string `json:"brand" validate:"omitempty,max=255"`
	ModelNumber *string `json:"model_number" validate:"omitempty,max=255"`
}

type UpdateDeviceTemplateReq struct {
	Id             string     `json:"id" validate:"required,max=36"`
	Name           *string    `json:"name" validate:"omitempty,max=255"`
	Author         *string    `json:"author" validate:"omitempty,max=99"`
	Version        *string    `json:"version" validate:"omitempty,max=36"`
	Description    *string    `json:"description" validate:"omitempty,max=500"`
	Remark         *string    `json:"remark" validate:"omitempty,max=255"`
	Path           *string    `json:"path" validate:"omitempty,max=255"`
	Label          *string    `json:"label" validate:"omitempty,max=255"`
	WebChartConfig *string    `json:"web_chart_config" validate:"omitempty"`
	AppChartConfig *string    `json:"app_chart_config" validate:"omitempty"`
	UpdatedAt      *time.Time `json:"updated_at" validate:"omitempty"`
	Brand          *string    `json:"brand" validate:"omitempty,max=255"`
	ModelNumber    *string    `json:"model_number" validate:"omitempty,max=255"`
}

type GetDeviceTemplateListByPageReq struct {
	PageReq
	Name *string `json:"name" form:"name" validate:"omitempty,max=255"`
}
type GetDeviceTemplateMenuReq struct {
	Name *string `json:"name" form:"name" validate:"omitempty,max=255"`
}

type GetDeviceTemplateRsp struct {
	Id           string                 `json:"id"`
	Name         string                 `json:"name"`
	TemplateType int16                  `json:"template_type"`
	Author       string                 `json:"author"`
	Version      string                 `json:"version"`
	Description  string                 `json:"description"`
	TenantId     string                 `json:"tenant_id"`
	Data         map[string]interface{} `json:"data"`
	PublicFlag   int16                  `json:"public_flag"`
	Remark       string                 `json:"remark"`
	CreatedAt    time.Time              `json:"created_at"`
	UpdatedAt    time.Time              `json:"updated_at"`
}

// GetDeviceTemplateStatsReq 获取设备物模型统计请求
type GetDeviceTemplateStatsReq struct {
	DeviceTemplateID string `json:"device_template_id" form:"device_template_id" validate:"required,max=36"` // 物模型ID
}

// GetDeviceTemplateStatsRsp 获取设备物模型统计响应
type GetDeviceTemplateStatsRsp struct {
	DeviceTemplateID string `json:"device_template_id"` // 物模型ID
	Name             string `json:"name"`               // 物模型名称
	Label            string `json:"label"`              // 标签
	TotalDevices     int64  `json:"total_devices"`      // 关联设备总数
	OnlineDevices    int64  `json:"online_devices"`     // 在线设备数
}

// GetDeviceTemplateSelectorReq 获取设备物模型选择器请求
type GetDeviceTemplateSelectorReq struct {
	Name             *string `json:"name" form:"name" validate:"omitempty,max=255"`                            // 物模型名称（模糊匹配）
	Label            *string `json:"label" form:"label" validate:"omitempty,max=255"`                          // 标签（模糊匹配）
	DeviceTemplateID *string `json:"device_template_id" form:"device_template_id" validate:"omitempty,max=36"` // 物模型ID（精确匹配）
}

// GetDeviceTemplateSelectorRsp 获取设备物模型选择器响应
type GetDeviceTemplateSelectorRsp struct {
	ID    string  `json:"id"`    // 物模型ID
	Name  string  `json:"name"`  // 物模型名称
	Label *string `json:"label"` // 标签
}

// MarketLoginReq 市场登录请求
type MarketLoginReq struct {
	Username string `json:"username" validate:"required"`
	Password string `json:"password" validate:"required"`
}

// MarketLoginRsp 市场登录响应
type MarketLoginRsp struct {
	Token        string `json:"token"`
	RefreshToken string `json:"refresh_token,omitempty"`
	ExpiresIn    int64  `json:"expires_in,omitempty"`
	ExpiresAt    int64  `json:"expires_at,omitempty"`
}

// PublishToMarketReq 发布到市场请求 (本地接口接收)
// 发布单位是 device_config，包含凭证协议配置和它引用的 device_template（物模型+面板）
type PublishToMarketReq struct {
	PortableServiceAccessID string `json:"portable_service_access_id,omitempty" validate:"omitempty,max=36"`
	CoverURL                string `json:"cover_url"`
	DeviceConfigID          string `json:"device_config_id" validate:"required,max=36"` // 设备配置ID（主键）
	MarketToken             string `json:"market_token" validate:"required"`            // 用户在市场的登录 token
	MarketName              string `json:"market_name"`                                 // 市场展示名称
	Brand                   string `json:"brand"`                                       // 品牌
	Model                   string `json:"model"`                                       // 型号
	Category                string `json:"category"`                                    // 分类
	Version                 string `json:"version"`                                     // 版本号
	Author                  string `json:"author"`                                      // 作者
	Description             string `json:"description"`                                 // 描述
}

// DeviceConfigPayload 设备配置（凭证+协议）
type DeviceConfigPayload struct {
	Name           string                 `json:"name"`
	DeviceType     string                 `json:"device_type"`
	ProtocolType   string                 `json:"protocol_type"`
	VoucherType    string                 `json:"voucher_type"`
	ProtocolConfig map[string]interface{} `json:"protocol_config"`
	DeviceConnType string                 `json:"device_conn_type"`
	OtherConfig    map[string]interface{} `json:"other_config"`
	AdditionalInfo map[string]interface{} `json:"additional_info"`
	AutoRegister   int16                  `json:"auto_register"`
	ImageURL       string                 `json:"image_url,omitempty"`
}

// PublishTemplateReq 发布模板到市场的业务契约对象（发送给 market-service）
type PublishTemplateReq struct {
	NativeCoverURL   *string `json:"native_cover_url,omitempty"` // immutable model resource, independent of catalog cover
	CoverURL         string  `json:"cover_url,omitempty"`
	SourceTemplateID string  `json:"source_template_id"`
	Name             string  `json:"name"`
	Brand            string  `json:"brand"`
	Model            string  `json:"model"`
	Category         string  `json:"category"`
	Author           string  `json:"author"`
	Version          string  `json:"version"`
	Description      string  `json:"description"`
	// DeviceConfig 凭证协议配置
	DeviceConfig *DeviceConfigPayload `json:"device_config"`
	// TemplateDefinition 模板定义（面板+物模型）
	TemplateDefinition map[string]interface{} `json:"template_definition"`
	PluginDependencies []PluginDependency     `json:"plugin_dependencies"`
}

// MarketNativeThingModelDependency is a portable, version-pinned native
// thing-model dependency carried inside a device-template market package.
// Model and Resources use the native v2 command transport contract; source IDs
// are provenance only and are never used as target-environment references.
type MarketNativeThingModelDependency struct {
	ContractVersion         string                        `json:"contract_version"`
	SourceModelID           string                        `json:"source_model_id"`
	SourceSnapshotID        string                        `json:"source_snapshot_id"`
	SourceRevision          int                           `json:"source_revision"`
	SourceResourcesRevision int                           `json:"source_resources_revision"`
	SourceChecksum          string                        `json:"source_checksum"`
	DependencyChecksum      string                        `json:"dependency_checksum"`
	Model                   json.RawMessage               `json:"model"`
	Resources               json.RawMessage               `json:"resources"`
	Assets                  []MarketNativeThingModelAsset `json:"assets,omitempty"`
}

type MarketNativeThingModelAsset struct {
	Key    string `json:"key"`
	Source string `json:"source"`
}

// MarketPublishApiResponse 市场发布的标准响应
type MarketPublishApiResponse struct {
	Code    int         `json:"code"`
	Message string      `json:"message"`
	Data    interface{} `json:"data"`
}

// PluginDependency 协议插件依赖声明
type PluginDependency struct {
	PluginName string `json:"plugin_name"`           // 插件名称，如 "modbus-protocol"
	PluginType string `json:"plugin_type"`           // 插件类型，如 "protocol"
	MinVersion string `json:"min_version,omitempty"` // 最低版本要求
	Required   bool   `json:"required"`              // 是否必须
}

// InstallFromMarketReq 从市场安装模板请求
type InstallFromMarketReq struct {
	MarketTemplateID string `json:"market_template_id" validate:"required"`
	Version          string `json:"version" validate:"required"` // exact market version selected by the installer
	MarketToken      string `json:"market_token" validate:"required"`
}

// MarketTemplateListReq 市场模板列表请求（代理转发用）
type MarketTemplateListReq struct {
	Keyword  *string `json:"keyword" form:"keyword"`
	Category *string `json:"category" form:"category"`
	SortBy   *string `json:"sort_by" form:"sort_by"` // latest | hottest
	Page     int     `json:"page" form:"page"`
	PageSize int     `json:"page_size" form:"page_size"`
}

// MarketTemplateFullData 市场模板完整数据（从市场下载的完整定义）
type MarketTemplateFullData struct {
	CoverSHA256 string `json:"cover_sha256,omitempty"`
	Name        string `json:"name"`
	Brand       string `json:"brand"`
	ModelNumber string `json:"model_number"`
	Category    string `json:"category"`
	Author      string `json:"author"`
	VersionID   string `json:"version_id"`
	Version     string `json:"version"`
	Description string `json:"description"`
	CoverURL    string `json:"cover_url"`
	// 设备配置（凭证协议配置）
	DeviceConfig *DeviceConfigPayload `json:"device_config"`
	// 模板定义（物模型 + 面板配置）
	TemplateDefinition json.RawMessage    `json:"template_definition"`
	PluginDependencies []PluginDependency `json:"plugin_dependencies"`
}

// TemplateDefinitionPayload is decoded from raw JSON at the market boundary.
// Keeping it raw prevents native model enum/chart numbers from being rounded
// through float64 before checksum validation and import.

// InstallFromMarketRsp 安装响应（含插件缺失警告）
type InstallFromMarketRsp struct {
	PortableServiceAccessRequired bool               `json:"portable_service_access_required,omitempty"`
	DeviceConfigID                string             `json:"device_config_id"`
	DeviceTemplate                *DeviceTemplate    `json:"device_template"`
	DeviceConfig                  *DeviceConfig      `json:"device_config"` // 安装后创建的设备配置
	MissingPlugins                []PluginDependency `json:"missing_plugins,omitempty"`
}

// CreatePortableHTTPServiceAccessReq is an explicit tenant-local setup step after model import.
type CreatePortableHTTPServiceAccessReq struct {
	DeviceConfigID string `json:"device_config_id" validate:"required,max=36"`
	Endpoint       string `json:"endpoint" validate:"required,max=512"`
	AuthorizedCIDR string `json:"authorized_cidr" validate:"required,max=128"`
	OperationKey   string `json:"operation_key" validate:"required,max=200"`
}
