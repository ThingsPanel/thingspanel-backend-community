package service

import (
	"errors"
	"time"

	dal "project/internal/dal"
	model "project/internal/model"
	"project/pkg/errcode"
	utils "project/pkg/utils"

	groupstore "github.com/ThingsPanel/thingspanel-common-components/pkg/devicegroupstore"
	"github.com/ThingsPanel/thingspanel-common-components/pkg/devicemanagement/directory"
	"github.com/go-basic/uuid"
	"gorm.io/gorm"
)

type DeviceGroup struct{}

type TreeNode = groupstore.Node[TreeGroup]

type TreeGroup struct {
	*model.Group
	DeviceCount int64 `json:"device_count"`
}

func (*DeviceGroup) CreateDeviceGroup(req model.CreateDeviceGroupReq, claims *utils.UserClaims) error {
	now := time.Now().UTC()
	deviceGroup := model.Group{ID: uuid.New(), TenantID: claims.TenantID, Name: req.Name, Description: req.Description, Remark: req.Remark, Tier: -1, CreatedAt: now, UpdatedAt: now}
	if req.ParentId != nil && *req.ParentId != "0" {
		deviceGroup.ParentID = req.ParentId
	}
	if err := dal.CreateDeviceGroup(&deviceGroup); err != nil {
		if errors.Is(err, groupstore.ErrDuplicate) {
			return errcode.WithVars(203003, map[string]interface{}{"group_name": req.Name})
		}
		if errors.Is(err, gorm.ErrRecordNotFound) && req.ParentId != nil {
			return errcode.WithData(errcode.CodeDBError, map[string]interface{}{"error": err.Error(), "parent_id": *req.ParentId})
		}
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{"error": err.Error(), "group_id": deviceGroup.ID, "tenant_id": claims.TenantID})
	}

	return nil
}

func (*DeviceGroup) DeleteDeviceGroup(id string, claims *utils.UserClaims) error {
	return dal.DeleteDeviceGroup(id, claims.TenantID)
}

func (*DeviceGroup) UpdateDeviceGroup(req model.UpdateDeviceGroupReq, claims *utils.UserClaims) error {
	update := directory.GroupUpdate{ID: req.Id, ParentID: req.ParentId, TenantID: claims.TenantID, Name: req.Name, Remark: req.Remark, Description: req.Description}
	return update.Apply(func(id, tenant string) bool {
		_, err := dal.GetDeviceGroupDetail(id, tenant)
		return err == nil
	}, func(g directory.GroupUpdate, at time.Time) error {
		err := dal.UpdateDeviceGroup(&model.Group{ID: g.ID, ParentID: &g.ParentID, UpdatedAt: at, Name: g.Name, Remark: g.Remark, Description: g.Description, TenantID: g.TenantID})
		if err != nil {
			return errcode.WithData(errcode.CodeDBError, map[string]any{"error": err.Error(), "group_id": g.ID, "tenant_id": g.TenantID})
		}
		return nil
	}, func() error {
		return errcode.WithVars(errcode.CodeParamError, map[string]any{"error": "group_id_conflict", "message": "old group id is same as new group id", "group_id": req.Id, "parent_id": req.ParentId})
	},
		func() error { return errcode.New(errcode.CodeNoPermission) })
}

func (*DeviceGroup) GetDeviceGroupListByPage(req model.GetDeviceGroupsListByPageReq, userClaims *utils.UserClaims) (interface{}, error) {
	total, list, err := dal.GetDeviceGroupListByPage(req, userClaims.TenantID)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":     err.Error(),
			"tenant_id": userClaims.TenantID,
			"page":      req.Page,
			"page_size": req.PageSize,
		})
	}
	deviceGroupList := make(map[string]interface{})
	deviceGroupList["total"] = total
	deviceGroupList["list"] = list

	return deviceGroupList, err

}

func (*DeviceGroup) GetDeviceGroupByTree(userClaims *utils.UserClaims) (interface{}, error) {
	data, err := dal.GetDeviceGroupAll(userClaims.TenantID)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":     err.Error(),
			"tenant_id": userClaims.TenantID,
		}), nil
	}
	counts, err := dal.GetDeviceGroupDeviceCounts(userClaims.TenantID)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":     err.Error(),
			"tenant_id": userClaims.TenantID,
		}), nil
	}

	groups := make([]*TreeGroup, 0, len(data))
	for _, group := range data {
		groups = append(groups, &TreeGroup{Group: group, DeviceCount: counts[group.ID]})
	}
	return groupstore.Forest(groups, func(g *TreeGroup) (string, *string) { return g.ID, g.ParentID }), nil

}

func (*DeviceGroup) GetDeviceGroupCounts(userClaims *utils.UserClaims) (*model.DeviceGroupCounts, error) {
	counts, err := dal.GetDeviceGroupCounts(userClaims.TenantID)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":     err.Error(),
			"tenant_id": userClaims.TenantID,
		})
	}
	return counts, nil
}

func (*DeviceGroup) GetDeviceGroupDetail(id string, claims *utils.UserClaims) (interface{}, error) {

	dataMap := make(map[string]interface{})

	data, err := dal.GetDeviceGroupDetail(id, claims.TenantID)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":    err.Error(),
			"group_id": id,
		}), nil
	}

	tier, err := dal.GetDeviceGroupTierById(id, claims.TenantID)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":    err.Error(),
			"group_id": id,
		}), nil
	}

	statistics, err := dal.GetDeviceGroupStatistics(id, data.TenantID)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":    err.Error(),
			"group_id": id,
		}), nil
	}

	dataMap["detail"] = data
	dataMap["tier"] = tier
	dataMap["statistics"] = statistics

	return dataMap, nil
}

func (*DeviceGroup) CreateDeviceGroupRelation(req model.CreateDeviceGroupRelationReq, claims *utils.UserClaims) error {
	return changeGroupMembers(req.GroupId, req.DeviceIDList, true, claims)
}
func (*DeviceGroup) DeleteDeviceGroupRelation(groupID, deviceID string, claims *utils.UserClaims) error {
	return changeGroupMembers(groupID, []string{deviceID}, false, claims)
}
func changeGroupMembers(groupID string, ids []string, add bool, claims *utils.UserClaims) error {
	if _, err := dal.GetDeviceGroupDetail(groupID, claims.TenantID); err != nil {
		return errcode.New(errcode.CodeNoPermission)
	}
	return dal.ChangeGroupMembers(claims.TenantID, groupID, ids, add, func(id string) error {
		device, err := dal.GetDeviceByID(id)
		if err != nil || device == nil || device.TenantID != claims.TenantID {
			return errcode.New(errcode.CodeNoPermission)
		}
		return nil
	})
}

func (*DeviceGroup) GetDeviceGroupRelation(req model.GetDeviceListByGroup, claims *utils.UserClaims) (interface{}, error) {
	if _, err := dal.GetDeviceGroupDetail(req.GroupId, claims.TenantID); err != nil {
		return nil, errcode.New(errcode.CodeNoPermission)
	}

	total, list, err := dal.GetRGroupDeviceByGroupId(req, claims.TenantID)
	if err != nil {
		return nil, err
	}
	devicesList := make(map[string]interface{})
	devicesList["total"] = total
	devicesList["list"] = list

	return devicesList, err
}

func (*DeviceGroup) GetDeviceGroupByDeviceId(device_id string, claims *utils.UserClaims) (interface{}, error) {
	device, err := dal.GetDeviceByID(device_id)
	if err != nil || device.TenantID != claims.TenantID {
		return nil, errcode.New(errcode.CodeNoPermission)
	}

	return dal.GroupPathsByDevice(claims.TenantID, device_id)
}
