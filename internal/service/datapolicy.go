package service

import (
	"github.com/ThingsPanel/thingspanel-common-components/pkg/platformmanagement"
	dal "project/internal/dal"
	model "project/internal/model"
	"project/pkg/errcode"
	"time"

	"github.com/sirupsen/logrus"
)

type DataPolicy struct{}

func (*DataPolicy) UpdateDataPolicy(UpdateDataPolicyReq *model.UpdateDataPolicyReq) error {
	var datapolicy = model.DataPolicy{}
	datapolicy.ID = UpdateDataPolicyReq.Id
	datapolicy.RetentionDay = UpdateDataPolicyReq.RetentionDays
	datapolicy.Enabled = UpdateDataPolicyReq.Enabled
	datapolicy.Remark = UpdateDataPolicyReq.Remark
	err := dal.UpdateDataPolicy(&datapolicy)
	if err != nil {
		logrus.Error(err)
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	return err
}

func (*DataPolicy) GetDataPolicyListByPage(Params *model.GetDataPolicyListByPageReq) (map[string]interface{}, error) {

	total, list, err := dal.GetDataPolicyListByPage(Params)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	datapolicyListRsp := make(map[string]interface{})
	datapolicyListRsp["total"] = total
	datapolicyListRsp["list"] = list

	return datapolicyListRsp, err
}

func (*DataPolicy) CleanSystemDataByCron() error {
	data, err := dal.GetDataPolicy()
	if err != nil {
		return err
	}

	now := time.Now()
	for _, v := range data {
		cutoff, due := platformmanagement.Cutoff(now, v.Enabled, v.DataType, v.RetentionDay, v.LastCleanupTime)
		if !due {
			continue
		}
		switch v.DataType {
		case platformmanagement.Telemetry:
			err = cleanupPlatformTelemetry(cutoff.UnixMilli())
		case platformmanagement.OperationLogs:
			err = dal.DeleteOperationLogsByTime(cutoff)
		}
		if err != nil {
			return err
		}
		if err := dal.UpdateDataPolicy(&model.DataPolicy{
			ID: v.ID, LastCleanupTime: &now, LastCleanupDataTime: &cutoff,
		}); err != nil {
			return err
		}
	}
	return nil
}
