package service

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/go-basic/uuid"
	"github.com/sirupsen/logrus"
	bc "project/internal/brokercontract"
	model "project/internal/model"
	"project/pkg/errcode"
	utils "project/pkg/utils"
	"time"
)

type ExpectedData struct{}

func mergeIdentifyAndPayload(identify string, paramsStr *string, timeout ...*int) (string, error) {
	// 创建包含 identify 和 params 的 map
	mergedData := map[string]interface{}{
		"method": identify,
	}
	if len(timeout) > 0 && timeout[0] != nil {
		if *timeout[0] < 1 || *timeout[0] > 300 {
			return "", fmt.Errorf("ack_timeout_seconds must be between 1 and 300")
		}
		mergedData["ack_timeout_seconds"] = *timeout[0]
	}
	// 解析 payload 为 map
	if paramsStr != nil {
		var params any
		err := json.Unmarshal([]byte(*paramsStr), &params)
		if err != nil {
			return "", fmt.Errorf("error parsing payload JSON: %v", err)
		}
		mergedData["params"] = params
	}

	// 将合并后的 map 转换为 JSON 字符串
	mergedJSON, err := json.Marshal(mergedData)
	if err != nil {
		return "", fmt.Errorf("error marshaling merged data to JSON: %v", err)
	}

	return string(mergedJSON), nil
}

// 创建预期数据
func (e *ExpectedData) Create(ctx context.Context, req *model.CreateExpectedDataReq, userClaims *utils.UserClaims) (*model.ExpectedData, error) {
	if ctx == nil || req == nil {
		return nil, errcode.WithData(errcode.CodeParamError, map[string]interface{}{"request": "expected message request is required"})
	}
	if req.SendType != "telemetry" && req.SendType != "attribute" && req.SendType != "command" {
		return nil, errcode.WithData(errcode.CodeParamError, map[string]interface{}{"send_type": "unsupported expected message type"})
	}
	if req.SendType == "command" {
		if req.Identify == nil {
			return nil, errcode.WithData(errcode.CodeParamError, map[string]interface{}{
				"identify": "identify is required",
			})
		}
		if req.Payload != nil {
			if err := bc.ValidateUniqueJSON([]byte(*req.Payload)); err != nil {
				return nil, errcode.WithData(errcode.CodeParamError, map[string]interface{}{"payload": "payload must be valid unique JSON"})
			}
		}
		// 将identify和payload合并成一个json字符串
		payload, err := mergeIdentifyAndPayload(*req.Identify, req.Payload, req.AckTimeoutSeconds)
		if err != nil {
			return nil, errcode.WithData(errcode.CodeParamError, map[string]interface{}{
				"payload": err.Error(),
			})
		}
		req.Payload = &payload
	} else if req.Payload == nil {
		return nil, errcode.WithData(errcode.CodeParamError, map[string]interface{}{
			"payload": "payload is required",
		})
	}
	if userClaims == nil || userClaims.ID == "" || userClaims.TenantID == "" {
		return nil, errcode.WithData(errcode.CodeParamError, map[string]interface{}{"caller": "authenticated caller is required"})
	}
	{
		if len(*req.Payload) == 0 || len(*req.Payload) > 1<<20 || bc.ValidateUniqueJSON([]byte(*req.Payload)) != nil {
			return nil, errcode.WithData(errcode.CodeParamError, map[string]interface{}{"payload": "payload must be valid unique JSON within 1 MiB"})
		}
		var payloadObject map[string]any
		if err := json.Unmarshal([]byte(*req.Payload), &payloadObject); err != nil || payloadObject == nil {
			return nil, errcode.WithData(errcode.CodeParamError, map[string]interface{}{"payload": "payload must be a JSON object"})
		}
	}
	// 创建预期数据
	ed := &model.ExpectedData{
		ID:         uuid.New(),
		DeviceID:   req.DeviceID,
		SendType:   req.SendType,
		Payload:    *req.Payload,
		CreatedAt:  time.Now(),
		Status:     "pending",
		ExpiryTime: req.Expiry,
		Label:      req.Label,
		TenantID:   userClaims.TenantID,
	}
	if ed.ExpiryTime != nil && !ed.ExpiryTime.After(time.Now()) {
		return nil, errcode.WithData(errcode.CodeParamError, map[string]interface{}{"expiry": "expiry must be in the future"})
	}
	err := e.createIngress(ctx, ed, userClaims)
	if err != nil {
		logrus.Error(err)
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}

	if err := sendExpectedIngress(ctx, req.DeviceID); err != nil {
		logrus.WithError(err).WithField("expectedDataID", ed.ID).Warn("预期消息已保存，等待持久发送重试")
	}
	return getExpectedDataGlobal(ctx, ed.ID)

}

// 删除预期数据
func (*ExpectedData) DeleteScoped(ctx context.Context, id string, claims *utils.UserClaims) error {
	return deleteExpectedScoped(ctx, id, claims)
}

// 发送预期数据
func (*ExpectedData) Send(ctx context.Context, deviceID string) error {
	return sendExpectedIngress(ctx, deviceID)
}
