package service

import (
	"context"
	"encoding/json"
	"errors"
	"gorm.io/gorm"
	"gorm.io/plugin/dbresolver"

	"github.com/ThingsPanel/thingspanel-common-components/pkg/deviceevidence"
	dal "project/internal/dal"
	model "project/internal/model"
	"project/pkg/errcode"
	"project/pkg/global"
	utils "project/pkg/utils"
)

type AttributeData struct{}

func (*AttributeData) GetAttributeDataList(device_id string) (interface{}, error) {
	data, err := dal.GetAttributeDataListWithDeviceName(device_id)
	if err != nil {
		return nil, err
	}

	return deviceevidence.AttributeRows(device_id, data), nil
}

func (*AttributeData) DeleteAttributeDataAuthorized(ctx context.Context, id string, claims *utils.UserClaims) error {
	if claims == nil || claims.ID == "" || id == "" || (claims.Authority != dal.SYS_ADMIN && claims.TenantID == "") {
		return errcode.New(errcode.CodeNoPermission)
	}
	if global.DB == nil {
		return errcode.New(errcode.CodeDBError)
	}
	// Scope the DELETE itself, so changing a row's device between an ownership
	// lookup and mutation cannot turn this into a cross-tenant write.
	db := global.DB.WithContext(ctx).Clauses(dbresolver.Write)
	devices := db.Session(&gorm.Session{}).Model(&model.Device{}).Select("id")
	if claims.Authority != dal.SYS_ADMIN {
		devices = devices.Where("tenant_id = ?", claims.TenantID)
	}
	result := db.Where("id = ? AND device_id IN (?)", id, devices).Delete(&model.AttributeData{})
	if result.Error != nil {
		return errcode.New(errcode.CodeDBError)
	}
	if result.RowsAffected != 1 {
		return errcode.New(errcode.CodeNoPermission)
	}
	return nil
}

func (*AttributeData) GetAttributeSetLogsDataListByPage(req model.GetAttributeSetLogsListByPageReq) (interface{}, error) {
	count, data, err := dal.GetAttributeSetLogsDataListByPage(req)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}

	dataMap := make(map[string]interface{})
	dataMap["count"] = count
	dataMap["list"] = data

	return dataMap, nil
}

// 根据key查询设备属性
func (*AttributeData) GetAttributeDataByKey(req model.GetDataListByKeyReq) (interface{}, error) {
	dataMap := make(map[string]interface{})

	data, err := dal.GetAttributeDataByKey(req)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return dataMap, nil
		}
		return dataMap, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}

	return deviceevidence.AttributeByKey((*deviceevidence.Attribute)(data)), nil
}

func (a *AttributeData) AttributePutMessage(ctx context.Context, operatorID string, putMessageReq *model.AttributePutMessage, operationType string) error {
	if putMessageReq == nil || operationType != "1" {
		return errors.New("standard attribute control requires an authenticated manual request")
	}
	_, err := submitStandardControl(ctx, operatorID, putMessageReq.DeviceID, "attribute", putMessageReq.Value)
	return err
}

func (a *AttributeData) AttributeGetMessage(claims *utils.UserClaims, req *model.AttributeGetMessageReq) error {
	if claims == nil || req == nil {
		return errors.New("attribute query caller is required")
	}
	keys := req.Keys
	if keys == nil {
		keys = []string{}
	}
	payload, err := json.Marshal(map[string]any{"keys": keys})
	if err != nil {
		return err
	}
	_, err = submitStandardControl(context.Background(), claims.ID, req.DeviceID, "attribute_get", string(payload))
	return err
}
