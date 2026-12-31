package dal

import (
	"sort"

	model "project/internal/model"
	query "project/internal/query"
	global "project/pkg/global"

	groupstore "github.com/ThingsPanel/thingspanel-common-components/pkg/devicegroupstore"
)

type DeviceGroupPath struct {
	DeviceID  string `gorm:"column:device_id"`
	GroupPath string `gorm:"column:group_path"`
}

// GetDeviceGroupPathsByDeviceIDs returns every directly assigned group's full
// hierarchy for a page of devices in one query.
func GetDeviceGroupPathsByDeviceIDs(deviceIDs []string, tenantID string, allTenants bool) ([]DeviceGroupPath, error) {
	if len(deviceIDs) == 0 {
		return []DeviceGroupPath{}, nil
	}

	rows, err := groupstore.DevicePaths(global.DB, deviceIDs, tenantID, allTenants)
	if err != nil {
		return nil, err
	}
	paths := make([]DeviceGroupPath, 0, len(rows))
	for _, r := range rows {
		paths = append(paths, DeviceGroupPath{DeviceID: r.DeviceID, GroupPath: r.GroupPath})
	}
	sort.SliceStable(paths, func(i, j int) bool {
		if paths[i].DeviceID != paths[j].DeviceID {
			return paths[i].DeviceID < paths[j].DeviceID
		}
		return paths[i].GroupPath < paths[j].GroupPath
	})
	return paths, nil
}

func GetRGroupDeviceByGroupId(req model.GetDeviceListByGroup, tenantID string) (int64, interface{}, error) {
	return groupstore.Members[model.GetDeviceListByGroupRsp](global.DB, tenantID, req.GroupId, req.Page, req.PageSize)
}

func GetDeviceSelectByGroupId(tenantID, id, name string, bind int) ([]map[string]interface{}, error) {
	return groupstore.SelectDevices(global.DB, groupstore.Scope{Tenant: tenantID, All: true}, id, name, bind)
}

func GetDeviceIdsByGroupIds(group_ids []string) ([]string, error) {
	return groupstore.DirectDeviceIDs(global.DB, group_ids)
}

func GetDeviceIdsByDeviceConfigId(deviceConfigIds []string) ([]string, error) {
	var result []string
	err := query.Device.Where(query.Device.DeviceConfigID.In(deviceConfigIds...)).Pluck(query.Device.ID, &result)

	return result, err
}
