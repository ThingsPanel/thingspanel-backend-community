package dal

import (
	"context"
	"encoding/json"
	"fmt"
	"project/pkg/constant"
	"project/pkg/global"
	"strconv"
	"time"

	model "project/internal/model"
	query "project/internal/query"

	"github.com/sirupsen/logrus"
)

func GetCommandSetLogsDataListByPage(req model.GetCommandSetLogsListByPageReq) (int64, any, error) {

	var count int64
	q := query.CommandSetLog
	d := query.Device
	dc := query.DeviceConfig
	dmc := query.DeviceModelCommand
	u := query.User

	queryBuilder := q.WithContext(context.Background())
	queryBuilder = queryBuilder.LeftJoin(d, d.ID.EqCol(q.DeviceID))
	queryBuilder = queryBuilder.LeftJoin(dc, dc.ID.EqCol(d.DeviceConfigID))
	queryBuilder = queryBuilder.LeftJoin(dmc, dmc.DeviceTemplateID.EqCol(dc.DeviceTemplateID), dmc.DataIdentifier.EqCol(q.Identify))
	queryBuilder = queryBuilder.LeftJoin(u, u.ID.EqCol(q.UserID))

	queryBuilder = queryBuilder.Where(q.DeviceID.Eq(req.DeviceId))

	if req.Status != nil {
		queryBuilder = queryBuilder.Where(q.Status.Eq(*req.Status))
	}
	if req.OperationType != nil {
		queryBuilder = queryBuilder.Where(q.OperationType.Eq(*req.OperationType))
	}
	if req.IdentifyName != nil {
		queryBuilder = queryBuilder.Where(dmc.DataName.Like("%" + *req.IdentifyName + "%"))
	}
	count, err := queryBuilder.Count()
	if err != nil {
		logrus.Error(err)
		return count, nil, err
	}

	if req.Page != 0 && req.PageSize != 0 {
		queryBuilder = queryBuilder.Limit(req.PageSize)
		queryBuilder = queryBuilder.Offset((req.Page - 1) * req.PageSize)
	}
	queryBuilder = queryBuilder.Order(q.CreatedAt.Desc())
	var list []map[string]interface{}

	err = queryBuilder.Select(q.ALL, dmc.DataName.As("identify_name"), u.Name.As("username")).Scan(&list)
	if err != nil {
		logrus.Error(err)
		return count, list, err
	}

	return count, list, nil

}

type CommandSetLogsQuery struct {
}

func (CommandSetLogsQuery) Create(ctx context.Context, info *model.CommandSetLog) (id string, err error) {
	command := query.CommandSetLog

	err = command.WithContext(ctx).Create(info)
	if err != nil {
		logrus.Error("[CommandSetLogsQuery]create failed:", err)
	}
	return info.ID, err
}

func (CommandSetLogsQuery) CommandResultUpdate(ctx context.Context, logId string, response model.MqttResponse) {
	command := query.CommandSetLog
	valueByte, _ := json.Marshal(response)
	values := string(valueByte)
	updates := model.CommandSetLog{
		RspDatum: &values,
	}
	if response.Result == 0 {
		status := strconv.Itoa(constant.ResponseStatusOk)
		updates.Status = &status
		updates.ErrorMessage = &response.Message
		//updates["status"] = constant.CommandStatusOk
	} else {
		//updates["status"] = constant.CommandStatusFailed
		//updates["error_message"] = response.Message
		status := strconv.Itoa(constant.ResponseSStatusFailed)
		updates.Status = &status
		updates.ErrorMessage = &response.Message
	}
	//updates["rsp_data"] = string(values)
	_, err := command.WithContext(ctx).Where(command.ID.Eq(logId)).Updates(updates)
	if err != nil {
		logrus.Error("[CommandSetLogsQuery]create failed:", err)
	}

}

func (CommandSetLogsQuery) Update(ctx context.Context, info *model.CommandSetLog) error {
	command := query.CommandSetLog

	result, err := command.WithContext(ctx).Where(command.MessageID.Eq(*info.MessageID)).Updates(info)
	if err != nil {
		logrus.Error("[CommandSetLogsQuery]update failed:", err)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("no data updated")
	}
	return err
}

func (CommandSetLogsQuery) FilterOneHourByMessageID(messageId string) (*model.CommandSetLog, error) {
	command := query.CommandSetLog
	nowTime := time.Now().UTC()

	log, err := command.Where(command.MessageID.Eq(messageId)).
		Where(command.CreatedAt.Gte(nowTime.Add(-time.Hour))).
		Select().
		First()
	if err != nil {
		logrus.Error("[CommandSetLogsQuery]FilterByMessageID failed:", err)
	}
	return log, err

}

// 删除命令历史数据，带事务
func DeleteCommandSetLogsByDeviceId(deviceId string, tx *query.QueryTx) error {
	_, err := tx.CommandSetLog.Where(query.CommandSetLog.DeviceID.Eq(deviceId)).Delete()
	return err
}

// CreateCommandSetLog 创建命令日志
func CreateCommandSetLog(log *model.CommandSetLog) error {
	return query.CommandSetLog.Create(log)
}

// GetCommandSetLogByMessageID 根据 message_id 和 device_id 查询日志（提升性能）
func GetCommandSetLogByMessageID(messageID string, deviceID string) (*model.CommandSetLog, error) {
	return query.CommandSetLog.
		Where(query.CommandSetLog.MessageID.Eq(messageID)).
		Where(query.CommandSetLog.DeviceID.Eq(deviceID)). // ✨ 添加 device_id
		First()
}

// GetCommandSetLogByMessageIDAndTenant returns a command log only when its device belongs to the caller's tenant.
func GetCommandSetLogByMessageIDAndTenant(ctx context.Context, messageID, tenantID string) (*model.CommandSetLog, error) {
	return query.CommandSetLog.WithContext(ctx).
		Join(query.Device, query.Device.ID.EqCol(query.CommandSetLog.DeviceID)).
		Where(query.CommandSetLog.MessageID.Eq(messageID), query.Device.TenantID.Eq(tenantID)).
		First()
}

// GetCommandSetLogByMessageIDOnly resolves the command owner when an MQTT ACK omits device_id.
func GetCommandSetLogByMessageIDOnly(ctx context.Context, messageID string) (*model.CommandSetLog, error) {
	return query.CommandSetLog.WithContext(ctx).
		Where(query.CommandSetLog.MessageID.Eq(messageID)).
		First()
}

// GetCommandSetLogsByPage 分页查询命令下发日志
func GetCommandSetLogsByPage(req *model.GetCommandSetLogsListByPageReq, durable bool) ([]*model.CommandSetLogEntry, int64, error) {
	q, status, errorMessage, deliveryState := downlinkLogState(
		global.DB.Table("command_set_logs AS a"),
		durable, []string{"device.command", "device.command.plan", "expected.command", "automation.command", "native_automation.command"},
	)

	// 设备ID过滤（字段名是 DeviceId，不是 DeviceID）
	if req.DeviceId != "" {
		q = q.Where("a.device_id = ?", req.DeviceId)
	}

	// 状态过滤
	if req.Status != nil && *req.Status != "" {
		q = q.Where("("+status+") = ?", *req.Status)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var logs []*model.CommandSetLogEntry
	offset := (req.Page - 1) * req.PageSize
	err := q.Order("a.created_at DESC, a.id DESC").Offset(offset).Limit(req.PageSize).Select(
		"a.id, a.device_id, a.operation_type, a.message_id, a.data, a.rsp_data, a.created_at, a.user_id, a.description, a.identify, " +
			status + " AS status, " + errorMessage + " AS error_message, " + deliveryState + " AS delivery_state",
	).Find(&logs).Error

	return logs, total, err
}

// UpdateCommandSetLog 更新命令日志
func UpdateCommandSetLog(log *model.CommandSetLog) error {
	return query.CommandSetLog.Save(log)
}

// UpdateCommandPublishStatus advances pending commands without overwriting an
// acknowledgement that may have arrived before the publisher completed.
func UpdateCommandPublishStatus(messageID, deviceID, status, errorMsg string) (bool, error) {
	if status != "1" && status != "2" {
		return false, fmt.Errorf("invalid command publish status: %s", status)
	}
	command := query.CommandSetLog
	result, err := command.Where(
		command.MessageID.Eq(messageID),
		command.DeviceID.Eq(deviceID),
		command.Status.Eq("0"),
	).UpdateSimple(command.Status.Value(status), command.ErrorMessage.Value(errorMsg))
	if err != nil {
		return false, err
	}
	return result.RowsAffected > 0, nil
}
