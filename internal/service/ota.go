package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	dal "project/internal/dal"
	model "project/internal/model"
	query "project/internal/query"
	"project/mqtt/publish"
	"project/pkg/common"
	global "project/pkg/global"
	utils "project/pkg/utils"

	"github.com/go-basic/uuid"
	"github.com/sirupsen/logrus"
)

type OTA struct{}

func (*OTA) CreateOTAUpgradePackage(req *model.CreateOTAUpgradePackageReq, tenantID string) error {
	var ota = model.OtaUpgradePackage{}
	ota.ID = uuid.New()
	ota.Name = req.Name
	ota.Version = req.Version
	ota.TargetVersion = req.TargetVersion
	// 临时注释
	ota.DeviceConfigID = req.DeviceConfigID
	ota.Module = req.Module
	ota.PackageType = *req.PackageType
	ota.SignatureType = req.SignatureType

	// 生成文件签名
	fileurl := *req.PackageUrl
	filepath := strings.Replace(fileurl, "/api/v1/ota/download", "", 1)
	signature, err := utils.FileSign(filepath, *req.SignatureType)
	if err != nil {
		return err
	}
	ota.Signature = &signature

	ota.AdditionalInfo = req.AdditionalInfo
	defaultAdditionalInfo := "{}"
	if req.AdditionalInfo == nil || *req.AdditionalInfo == "" {
		ota.AdditionalInfo = &defaultAdditionalInfo
	}
	ota.Description = req.Description
	ota.PackageURL = req.PackageUrl
	ota.TenantID = &tenantID

	t := time.Now().UTC()
	ota.CreatedAt = t
	ota.UpdatedAt = &t
	ota.Remark = req.Remark
	err = dal.CreateOtaUpgradePackage(&ota)
	return err
}

func (*OTA) UpdateOTAUpgradePackage(req *model.UpdateOTAUpgradePackageReq) error {

	oldota, err := dal.GetOtaUpgradePackageByID(req.Id)
	if err != nil {
		return err
	}

	var ota = model.OtaUpgradePackage{}
	ota.ID = req.Id

	ota.Name = req.Name
	// ota.Version = req.Version
	// ota.TargetVersion = req.TargetVersion
	// 临时注释
	// ota.DeviceConfigsID = req.DeviceConfigsID
	// ota.Module = req.Module
	// ota.PackageType = *req.PackageType
	// ota.SignatureType = req.SignatureType
	ota.AdditionalInfo = req.AdditionalInfo
	ota.Description = req.Description
	ota.PackageURL = req.PackageUrl
	if req.PackageUrl != oldota.PackageURL {
		// 生成文件签名
		fileurl := *req.PackageUrl
		filepath := strings.Replace(fileurl, "/api/v1/ota/download", "", 1)
		signature, err := utils.FileSign(filepath, *req.SignatureType)
		if err != nil {
			return err
		}
		ota.Signature = &signature
	}

	t := time.Now().UTC()
	ota.UpdatedAt = &t
	ota.Remark = req.Remark
	info, err := dal.UpdateOtaUpgradePackage(&ota)
	if err != nil {
		return err
	}
	if info.RowsAffected == 0 {
		return fmt.Errorf("no data updated")
	}
	return nil
}

func (*OTA) DeleteOTAUpgradePackage(packageId string) error {
	err := dal.DeleteOtaUpgradePackage(packageId)
	return err
}

func (*OTA) GetOTAUpgradePackageListByPage(req *model.GetOTAUpgradePackageLisyByPageReq, userClaims *utils.UserClaims) (map[string]interface{}, error) {
	total, list, err := dal.GetOtaUpgradePackageListByPage(req, userClaims.TenantID)
	if err != nil {
		return nil, err
	}
	packageListRspMap := make(map[string]interface{})
	packageListRspMap["total"] = total
	packageListRspMap["list"] = list
	return packageListRspMap, nil

}

func checkOTATargets(q *query.Query, tenantID, packageID string, ids []string) error {
	if tenantID == "" || len(ids) == 0 {
		return fmt.Errorf("missing OTA tenant or devices")
	}
	pkg := q.OtaUpgradePackage
	if _, err := pkg.Select(pkg.ID).Where(pkg.ID.Eq(packageID), pkg.TenantID.Eq(tenantID)).First(); err != nil {
		return err
	}
	d := q.Device
	n, err := d.Where(d.ID.In(ids...), d.TenantID.Eq(tenantID)).Count()
	if err != nil {
		return err
	}
	if n != int64(len(ids)) {
		return fmt.Errorf("invalid or duplicate OTA devices")
	}
	return nil
}

func otaPackageForTask(q *query.Query, taskID, tenantID string) (*model.OtaUpgradePackage, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("missing OTA tenant")
	}
	task := q.OtaUpgradeTask
	t, err := task.Select(task.OtaUpgradePackageID).Where(task.ID.Eq(taskID)).First()
	if err != nil {
		return nil, err
	}
	pkg := q.OtaUpgradePackage
	return pkg.Where(pkg.ID.Eq(t.OtaUpgradePackageID), pkg.TenantID.Eq(tenantID)).First()
}

func otherOTATasks(q *query.Query, detail *model.OtaUpgradeTaskDetail) (int64, error) {
	d := q.OtaUpgradeTaskDetail
	return d.Where(d.DeviceID.Eq(detail.DeviceID), d.ID.Neq(detail.ID), d.Status.Lt(4)).Count()
}

func (o *OTA) CreateOTAUpgradeTask(req *model.CreateOTAUpgradeTaskReq, tenantID string) error {
	if err := requireLegacyDownlink("OTA control"); err != nil {
		return err
	}
	if err := checkOTATargets(query.Q, tenantID, req.OTAUpgradePackageId, req.DeviceIdList); err != nil {
		return err
	}
	tasks, err := dal.CreateOTAUpgradeTaskWithDetail(req)
	if err == nil {
		go func() {
			for _, t := range tasks {
				o.PushOTAUpgradePackage(t, tenantID)
			}
		}()
	}
	return err
}

func (*OTA) DeleteOTAUpgradeTask(id string) error {
	err := dal.DeleteOTAUpgradeTask(id)
	return err
}

func (*OTA) GetOTAUpgradeTaskListByPage(req *model.GetOTAUpgradeTaskListByPageReq) (map[string]interface{}, error) {
	total, list, err := dal.GetOtaUpgradeTaskListByPage(req)
	if err != nil {
		return nil, err
	}
	dataMap := make(map[string]interface{})
	dataMap["total"] = total
	dataMap["list"] = list
	return dataMap, nil
}

func (*OTA) GetOTAUpgradeTaskDetailListByPage(req *model.GetOTAUpgradeTaskDetailReq) (map[string]interface{}, error) {
	total, list, statistics, err := dal.GetOtaUpgradeTaskDetailListByPage(req)
	if err != nil {
		return nil, err
	}
	dataMap := make(map[string]interface{})
	dataMap["total"] = total
	dataMap["statistics"] = statistics
	dataMap["list"] = list
	return dataMap, nil
}

// 设备状态修改(请求参数1-取消升级 2-重新升级)
// 1-待推送 2-已推送 3-升级中 修改为已取消
// 5-升级失败 修改为待推送
// 4-升级成功 6-已取消 不修改
func (o *OTA) UpdateOTAUpgradeTaskStatus(req *model.UpdateOTAUpgradeTaskStatusReq, tenantID string) error {
	if req.Action == 1 {
		if err := requireLegacyDownlink("OTA control"); err != nil {
			return err
		}
	}
	taskDetail, err := query.OtaUpgradeTaskDetail.Where(query.OtaUpgradeTaskDetail.ID.Eq(req.Id)).First()
	if err != nil {
		return err
	}
	if _, err := otaPackageForTask(query.Q, taskDetail.OtaUpgradeTaskID, tenantID); err != nil {
		return err
	}
	if _, err := query.Device.Select(query.Device.ID).Where(query.Device.ID.Eq(taskDetail.DeviceID), query.Device.TenantID.Eq(tenantID)).First(); err != nil {
		return err
	}
	if taskDetail.Status == 4 || taskDetail.Status == 6 {
		return fmt.Errorf("the task status cannot be modified")
	}
	// 升级成功的任务不能取消升级
	if req.Action == 6 && taskDetail.Status == 5 {
		return fmt.Errorf("the task status cannot be modified")
	}
	// 1-待推送 2-已推送 3-升级中 不能重新升级
	if req.Action == 1 && taskDetail.Status <= 3 {
		return fmt.Errorf("the task is upgrading")
	}
	t := time.Now().UTC()
	if req.Action == 6 {
		//取消升级
		taskDetail.Status = 6
		taskDetail.UpdatedAt = &t
		desc := "手动取消升级"
		taskDetail.StatusDescription = &desc
		_, err := query.OtaUpgradeTaskDetail.Updates(taskDetail)
		return err
	}
	if req.Action == 1 {
		desc := "手动开始重新升级"
		startStep := int16(0)
		//重新升级
		taskDetail.Status = 1
		taskDetail.UpdatedAt = &t
		taskDetail.StatusDescription = &desc
		taskDetail.Step = &startStep

		_, err := query.OtaUpgradeTaskDetail.Updates(taskDetail)
		if err != nil {
			return err
		}
		// 重新升级后推送升级包
		err = o.PushOTAUpgradePackage(taskDetail, tenantID)
		return err
	}

	return err
}
func (*OTA) PushOTAUpgradePackage(taskDetail *model.OtaUpgradeTaskDetail, tenantID string) error {
	if err := requireLegacyDownlink("OTA publish"); err != nil {
		return err
	}
	// 查看设备是否在线
	device, err := query.Device.Where(query.Device.ID.Eq(taskDetail.DeviceID), query.Device.TenantID.Eq(tenantID)).First()
	if err != nil {
		return err
	}
	if device.IsOnline != 1 {
		//修改设备升级任务信息
		taskDetail.Status = 5
		desc := "设备离线"
		taskDetail.StatusDescription = &desc
		t := time.Now().UTC()
		taskDetail.UpdatedAt = &t
		_, err := query.OtaUpgradeTaskDetail.Updates(taskDetail)
		if err != nil {
			return err
		}
		return fmt.Errorf("the device is offline")
	}
	// 查看设备是否有其他升级中的任务
	count, err := otherOTATasks(query.Q, taskDetail)
	if err != nil {
		return err
	}
	if count > 0 {
		//修改设备升级任务信息
		taskDetail.Status = 5
		desc := "上次升级未完成"
		taskDetail.StatusDescription = &desc
		t := time.Now().UTC()
		taskDetail.UpdatedAt = &t
		_, err := query.OtaUpgradeTaskDetail.Updates(taskDetail)
		if err != nil {
			return err
		}
		return fmt.Errorf("the device is upgrading")
	}
	// 推送升级包
	otapackage, err := otaPackageForTask(query.Q, taskDetail.OtaUpgradeTaskID, tenantID)
	if err != nil {
		return err
	}
	if otapackage.PackageURL == nil || strings.TrimSpace(*otapackage.PackageURL) == "" {
		return fmt.Errorf("missing OTA package URL")
	}
	var otamsg = make(map[string]interface{})
	// 获取随机九位数字并转换为字符串
	randNum, err := common.GetRandomNineDigits()
	if err != nil {
		return err
	}
	otamsg["id"] = randNum
	otamsg["code"] = "200"
	var otamsgparams = make(map[string]interface{})
	otamsgparams["version"] = otapackage.Version
	otamsgparams["size"] = "0"
	otamsgparams["url"] = global.OtaAddress + strings.TrimPrefix(*otapackage.PackageURL, ".")
	otamsgparams["signMethod"] = otapackage.SignatureType
	otamsgparams["sign"] = ""
	otamsgparams["module"] = otapackage.Module
	//其他配置格式成map
	var m map[string]interface{}
	if otapackage.AdditionalInfo != nil {
		if err := json.Unmarshal([]byte(*otapackage.AdditionalInfo), &m); err != nil {
			logrus.Error(err)
		}
	}
	otamsgparams["extData"] = m
	otamsg["params"] = otamsgparams
	palyload, json_err := json.Marshal(otamsg)
	if json_err != nil {
		logrus.Error(err)
	} else {
		// 修改设备升级任务信息
		//修改设备升级任务信息
		taskDetail.Status = 1
		desc := "已通知设备"
		taskDetail.StatusDescription = &desc
		t := time.Now().UTC()
		taskDetail.UpdatedAt = &t
		_, err := query.OtaUpgradeTaskDetail.Updates(taskDetail)
		if err != nil {
			return err
		}
		go publish.PublishOtaAdress(device.DeviceNumber, palyload)
	}

	return nil
}
