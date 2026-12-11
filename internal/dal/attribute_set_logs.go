package dal

import (
	"context"
	"encoding/json"
	"project/pkg/constant"
	"project/pkg/global"
	"strconv"

	model "project/internal/model"
	query "project/internal/query"

	"github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

func downlinkLogState(db *gorm.DB, durable bool, intents []string) (query *gorm.DB, status, errorMessage, deliveryState string) {
	if !durable {
		return db, "a.status", "a.error_message", "''"
	}
	// Legacy message IDs can be short strings. Cast only UUIDs and preserve the queue primary-key lookup.
	query = db.Joins(`LEFT JOIN broker_command_requests AS c
			ON c.id = CASE WHEN a.message_id ~* '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
				THEN a.message_id::uuid END AND c.device_id = a.device_id
			AND c.intent IN ?`, intents)
	status = `CASE c.state
			WHEN 'accepted' THEN '0' WHEN 'dispatching' THEN '0'
			WHEN 'broker_acknowledged' THEN '1'
			WHEN 'device_reported_success' THEN '3' WHEN 'device_reported_failure' THEN '4'
			WHEN 'expired' THEN '2' WHEN 'failed' THEN '2' WHEN 'fenced' THEN '2' WHEN 'unknown' THEN '2'
			ELSE a.status END`
	errorMessage = "COALESCE(NULLIF(c.last_error, ''), a.error_message)"
	deliveryState = `CASE WHEN c.state = 'failed' AND c.last_error = 'device acknowledgement timed out'
			THEN 'acknowledgement_timeout' ELSE COALESCE(c.state, '') END`
	return query, status, errorMessage, deliveryState
}

func GetAttributeSetLogsDataListByPage(req model.GetAttributeSetLogsListByPageReq, durable bool) (int64, []*model.AttributeSetLogEntry, error) {
	var count int64
	var list []*model.AttributeSetLogEntry
	queryBuilder, status, errorMessage, deliveryState := downlinkLogState(
		global.DB.Table("attribute_set_logs AS a").Where("a.device_id = ?", req.DeviceId),
		durable, []string{"control.attribute", "expected.attribute"},
	)
	if req.Status != nil {
		queryBuilder = queryBuilder.Where("("+status+") = ?", *req.Status)
	}
	if req.OperationType != nil {
		queryBuilder = queryBuilder.Where("a.operation_type = ?", *req.OperationType)
	}
	if err := queryBuilder.Count(&count).Error; err != nil {
		return count, nil, err
	}

	if req.Page != 0 && req.PageSize != 0 {
		queryBuilder = queryBuilder.Limit(req.PageSize).Offset((req.Page - 1) * req.PageSize)
	}
	err := queryBuilder.Order("a.created_at DESC, a.id DESC").Select(
		"a.id, a.device_id, a.operation_type, a.message_id, a.data, a.rsp_data, a.created_at, a.user_id, a.description, " +
			status + " AS status, " + errorMessage + " AS error_message, " + deliveryState + " AS delivery_state",
	).Find(&list).Error
	return count, list, err
}

type AttributeSetLogsQuery struct {
}

func (AttributeSetLogsQuery) Create(ctx context.Context, info *model.AttributeSetLog) (id string, err error) {
	attribute := query.AttributeSetLog

	err = attribute.WithContext(ctx).Create(info)
	if err != nil {
		logrus.Error("[AttributeSetLogsQuery]create failed:", err)
	}
	return info.ID, err
}

func (AttributeSetLogsQuery) SetAttributeResultUpdate(ctx context.Context, logId string, response model.MqttResponse) {
	attribute := query.AttributeSetLog
	valueByte, _ := json.Marshal(response)
	values := string(valueByte)
	updates := model.AttributeSetLog{
		RspDatum: &values,
	}
	if response.Result == 0 {
		status := strconv.Itoa(constant.ResponseStatusOk)
		updates.Status = &status
	} else {
		status := strconv.Itoa(constant.ResponseSStatusFailed)
		updates.Status = &status
		updates.ErrorMessage = &response.Message
	}
	//updates["rsp_data"] = string(values)
	_, err := attribute.WithContext(ctx).Where(attribute.ID.Eq(logId)).Updates(updates)
	if err != nil {
		logrus.Error("[CommandSetLogsQuery]create failed:", err)
	}

}

// 根据key查询设备属性
func GetAttributeDataByKey(req model.GetDataListByKeyReq) (*model.AttributeData, error) {
	data, err := query.AttributeData.WithContext(context.Background()).Where(query.AttributeData.DeviceID.Eq(req.DeviceId), query.AttributeData.Key.Eq(req.Key)).First()
	if err != nil {
		logrus.Error(err)
		return nil, err
	}
	return data, nil
}

// 删除属性下发历史数据，带事务
func DeleteAttributeDataByDeviceIdTx(deviceId string, tx *query.QueryTx) error {
	_, err := tx.AttributeSetLog.WithContext(context.Background()).Where(tx.AttributeSetLog.DeviceID.Eq(deviceId)).Delete()
	return err
}

// CreateAttributeSetLog 创建属性设置日志
func CreateAttributeSetLog(log *model.AttributeSetLog) error {
	return query.AttributeSetLog.Create(log)
}

// GetAttributeSetLogByMessageID 根据 message_id 和 device_id 查询日志（提升性能）
func GetAttributeSetLogByMessageID(messageID string, deviceID string) (*model.AttributeSetLog, error) {
	return query.AttributeSetLog.
		Where(query.AttributeSetLog.MessageID.Eq(messageID)).
		Where(query.AttributeSetLog.DeviceID.Eq(deviceID)). // ✨ 添加 device_id
		First()
}

// UpdateAttributeSetLog 更新属性设置日志
func UpdateAttributeSetLog(log *model.AttributeSetLog) error {
	return query.AttributeSetLog.Save(log)
}
