package dal

import (
	"context"

	model "project/internal/model"
	global "project/pkg/global"

	groupstore "github.com/ThingsPanel/thingspanel-common-components/pkg/devicegroupstore"
	"gorm.io/gorm"
)

func groupStore(db *gorm.DB) groupstore.Store {
	return groupstore.Store{DB: db, LockPrefix: "device-groups:"}
}

func CreateDeviceGroup(r *model.Group) error {
	return groupstore.Create(groupStore(global.DB), r.TenantID, r.Name, r.ParentID, r)
}

func DeleteDeviceGroup(id, tenantID string) error {
	return groupstore.Delete[model.Group](groupStore(global.DB), id, tenantID)
}

func UpdateDeviceGroup(r *model.Group) error {
	return groupstore.Update(groupStore(global.DB), r.TenantID, r.ID, r.ParentID, r)
}

func ChangeGroupMembers(tenant, group string, devices []string, add bool, check func(string) error) error {
	return groupstore.ChangeMembers(groupStore(global.DB), tenant, group, devices, add, check)
}

func GroupPathsByDevice(tenant, device string) ([]map[string]interface{}, error) {
	return groupstore.PathsByDevice(global.DB, tenant, device)
}

func GetDeviceGroupListByPage(req model.GetDeviceGroupsListByPageReq, tenantID string) (int64, interface{}, error) {
	return groupstore.Page[model.Group](global.DB, groupstore.Scope{Tenant: tenantID, All: true}, groupstore.Filter{Name: req.Name, Parent: req.ParentId, Page: req.Page, Size: req.PageSize})
}

func GetDeviceGroupAll(tenantID string) ([]*model.Group, error) {
	return groupstore.All[model.Group](global.DB, groupstore.Scope{Tenant: tenantID, All: true})
}

func GetDeviceGroupDeviceCounts(tenantID string) (map[string]int64, error) {
	return groupstore.Counts(context.Background(), global.DB, tenantID, nil, nil)
}

func GetDeviceGroupCounts(tenantID string) (*model.DeviceGroupCounts, error) {
	return groupstore.Totals[model.DeviceGroupCounts](global.DB, tenantID)
}

func GetDeviceGroupDetail(id, tenantID string) (*model.Group, error) {
	return groupstore.Detail[model.Group](global.DB, tenantID, id)
}

func GetDeviceGroupTierById(id, tenantID string) (map[string]interface{}, error) {
	return groupstore.Path(global.DB, tenantID, id)
}

func groupDeviceIDs(tenantID, id string) ([]string, error) {
	return groupstore.DeviceIDs(global.DB, tenantID, id)
}

func GetDeviceGroupStatistics(groupID, tenantID string) (*model.DeviceGroupStatistics, error) {
	return groupstore.Statistics[model.DeviceGroupStatistics](global.DB, tenantID, groupID, nil)
}

func GetGroupChildrenIds(id string) ([]string, error) {
	return groupstore.AdminSubtreeIDs(global.DB, id)
}
