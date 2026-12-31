package service

import (
	"github.com/ThingsPanel/thingspanel-common-components/pkg/devicemodel"
	"errors"
	"strings"

	dal "project/internal/dal"
	model "project/internal/model"
	"project/pkg/errcode"
	"project/pkg/global"
	utils "project/pkg/utils"

	"github.com/go-basic/uuid"
	"gorm.io/gorm"
)

type DeviceTemplate struct{}

var modelTemplates = devicemodel.Templates{
	NewID: uuid.New, RequiredName: func() error { return errcode.WithVars(100005, map[string]interface{}{"field": "name"}) },
	Invalid: mappingError(errcode.CodeParamError),
}

func (*DeviceTemplate) CreateDeviceTemplate(req model.CreateDeviceTemplateReq, claims *utils.UserClaims) (*model.DeviceTemplate, error) {

	deviceTemplate, err := modelTemplates.New(devicemodel.CreateDeviceTemplateReq(req), claims.TenantID)
	if err != nil {
		return nil, err
	}
	data, err := dal.CreateDeviceTemplate((*model.DeviceTemplate)(deviceTemplate))
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	return data, err
}

func (*DeviceTemplate) UpdateDeviceTemplate(req model.UpdateDeviceTemplateReq, claims *utils.UserClaims) (*model.DeviceTemplate, error) {
	// 根据ID 获取模版
	t, err := dal.GetDeviceTemplateById(req.Id)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	// 权限校验
	if t.Flag != nil && *t.Flag == dal.DEVICE_TEMPLATE_PUBLIC && claims.Authority == dal.TENANT_USER {
		return nil, errcode.New(errcode.CodeOpDenied)
	}
	edited, err := modelTemplates.Apply(devicemodel.DeviceTemplate(*t), devicemodel.UpdateDeviceTemplateReq(req))
	if err != nil {
		return nil, err
	}
	data, err := dal.UpdateDeviceTemplate((*model.DeviceTemplate)(edited))
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	return data, err
}

func (*DeviceTemplate) GetDeviceTemplate(id string) (*model.DeviceTemplate, error) {
	// 根据ID 获取模版
	t, err := dal.GetDeviceTemplateById(id)
	if err != nil {
		return t, err
	}

	return t, nil
}

func (*DeviceTemplate) GetDeviceTemplateById(id string) (*model.DeviceTemplate, error) {
	// 根据ID 获取模版
	t, err := dal.GetDeviceTemplateById(id)
	if err != nil {
		return t, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	return t, nil
}

// GetDeviceTemplateByDeviceId 根据设备ID获取模板
func (*DeviceTemplate) GetDeviceTemplateByDeviceId(deviceId string) (any, error) {
	// 根据ID 获取模版
	t, err := dal.GetDeviceTemplateByDeviceId(deviceId)
	if err != nil {
		return t, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	return t, nil
}

func (*DeviceTemplate) DeleteDeviceTemplate(id string, claims *utils.UserClaims) error {
	if claims == nil || strings.TrimSpace(claims.ID) == "" || strings.TrimSpace(claims.TenantID) == "" {
		return errcode.New(errcode.CodeNoPermission)
	}
	tx := global.DB.Begin()
	if tx.Error != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{"sql_error": tx.Error.Error()})
	}
	defer tx.Rollback()
	t, err := dal.LockTenantDeviceTemplate(tx, id, claims.TenantID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errcode.New(errcode.CodeNotFound)
		}
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}

	// 权限校验
	if t.Flag == nil || (*t.Flag != dal.DEVICE_TEMPLATE_PRIVATE && *t.Flag != dal.DEVICE_TEMPLATE_PUBLIC) {
		return errcode.New(errcode.CodeOpDenied)
	}
	if *t.Flag == dal.DEVICE_TEMPLATE_PUBLIC && claims.Authority == dal.TENANT_USER {
		return errcode.New(errcode.CodeOpDenied)
	}
	// 根据功能模板ID查询想关联的配置模板数量
	count, err := dal.CountTemplateConfigs(tx, t.ID)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
			"msg":       "get device config count by func template id error",
		})
	}
	if count > 0 {
		return errcode.WithVars(200050, map[string]interface{}{
			"count": count,
		})
	}

	affected, err := dal.DeleteTenantDeviceTemplate(tx, id, claims.TenantID)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	if affected != 1 {
		return errcode.New(errcode.CodeNotFound)
	}
	if err := tx.Commit().Error; err != nil {
		return errcode.NewWithMessage(errcode.CodeDBError, "device template deletion commit outcome unknown; reconcile before retry")
	}
	return nil
}

func (*DeviceTemplate) GetDeviceTemplateListByPage(req model.GetDeviceTemplateListByPageReq, claims *utils.UserClaims) (interface{}, error) {

	total, list, err := dal.GetDeviceTemplateListByPage(&req, claims)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}

	deviceTemplateMap := make(map[string]interface{})
	deviceTemplateMap["total"] = total
	deviceTemplateMap["list"] = list

	return deviceTemplateMap, nil
}

// 获取模板下拉菜单
func (*DeviceTemplate) GetDeviceTemplateMenu(req model.GetDeviceTemplateMenuReq, claims *utils.UserClaims) (interface{}, error) {

	data, err := dal.GetDeviceTemplateMenu(&req, claims)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	return data, nil
}

// GetDeviceTemplateStats 获取设备物模型统计信息
func (*DeviceTemplate) GetDeviceTemplateStats(req model.GetDeviceTemplateStatsReq, claims *utils.UserClaims) (*model.GetDeviceTemplateStatsRsp, error) {
	data, err := dal.GetDeviceTemplateStats(req.DeviceTemplateID, claims.TenantID)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	return data, nil
}

// GetDeviceTemplateSelector 获取设备物模型选择器列表
func (*DeviceTemplate) GetDeviceTemplateSelector(req model.GetDeviceTemplateSelectorReq, claims *utils.UserClaims) ([]*model.GetDeviceTemplateSelectorRsp, error) {
	data, err := dal.GetDeviceTemplateSelector(&req, claims.TenantID)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	return data, nil
}
