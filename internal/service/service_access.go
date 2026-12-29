package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"project/internal/dal"
	"project/internal/model"
	"project/internal/query"
	"project/pkg/errcode"
	utils "project/pkg/utils"
	"project/third_party/others/http_client"

	"github.com/go-basic/uuid"
	"github.com/sirupsen/logrus"
)

type ServiceAccess struct{}

// CreateAccess keeps the legacy in-process call compatible. Durable callers
// supply OperationKey and retain it across lost responses or process restarts.
func (s *ServiceAccess) CreateAccess(req *model.CreateAccessReq, claims *utils.UserClaims) (map[string]interface{}, error) {
	return s.CreateAccessContext(context.Background(), req, claims)
}

func (*ServiceAccess) CreateAccessContext(ctx context.Context, req *model.CreateAccessReq, claims *utils.UserClaims) (map[string]interface{}, error) {
	if err := requireAccessClaims(claims); err != nil {
		return nil, err
	}
	if req == nil || strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.ServicePluginID) == "" || req.Voucher == "" {
		return nil, errcode.New(errcode.CodeParamError)
	}
	if req.OperationKey != "" && !validServiceAccessOperationKey(req.OperationKey) {
		return nil, errcode.New(errcode.CodeParamError)
	}
	config := req.ServiceAccessConfig
	if config == "" {
		config = "{}"
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	access := model.ServiceAccess{
		ID: uuid.New(), TenantID: claims.TenantID, Name: req.Name,
		ServicePluginID: req.ServicePluginID, Voucher: req.Voucher,
		Description: &req.Description, ServiceAccessConfig: &config, Remark: &req.Remark,
		CreateAt: now, UpdateAt: now,
	}
	if req.OperationKey == "" {
		// Existing interactive clients retain their old response shape. This
		// path has no automatic-retry or original-key reconciliation promise.
		if err := query.ServiceAccess.WithContext(ctx).Create(&access); err != nil {
			return nil, errcode.NewWithMessage(errcode.CodeDBError, "service access creation failed or its outcome is unknown; reconcile before retry")
		}
		return map[string]interface{}{"id": access.ID}, nil
	}
	hash, err := serviceAccessCreateRequestHash(*req, claims)
	if err != nil {
		return nil, errcode.New(errcode.CodeParamError)
	}
	observation, err := dal.CreateServiceAccessWithOperation(ctx, &access, claims.ID, req.OperationKey, hash)
	if err != nil {
		return nil, serviceAccessOperationError(err)
	}
	return map[string]interface{}{
		"id": observation.ID, "protocol_version": observation.ProtocolVersion,
		"operation_key": observation.OperationKey, "request_hash": observation.RequestHash,
		"state": observation.State, "created_at": observation.CreatedAt, "replayed": observation.Replayed,
	}, nil
}

func (*ServiceAccess) GetCreateOperation(ctx context.Context, key string, claims *utils.UserClaims) (*model.ServiceAccessCreateObservation, error) {
	if err := requireAccessClaims(claims); err != nil {
		return nil, err
	}
	if !validServiceAccessOperationKey(key) {
		return nil, errcode.New(errcode.CodeParamError)
	}
	observation, err := dal.ReadServiceAccessCreateOperation(ctx, claims.TenantID, claims.ID, key)
	if err != nil {
		return nil, serviceAccessOperationError(err)
	}
	return observation, nil
}

func validServiceAccessOperationKey(key string) bool {
	if len(key) == 0 || len(key) > 200 {
		return false
	}
	for i, c := range []byte(key) {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		if i > 0 && (c == '.' || c == '_' || c == ':' || c == '-') {
			continue
		}
		return false
	}
	return true
}

func serviceAccessCreateRequestHash(req model.CreateAccessReq, claims *utils.UserClaims) (string, error) {
	req.OperationKey = ""
	if req.ServiceAccessConfig == "" {
		req.ServiceAccessConfig = "{}"
	}
	raw, err := json.Marshal(struct {
		Version         int
		Tenant, Subject string
		Request         model.CreateAccessReq
	}{1, claims.TenantID, claims.ID, req})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func serviceAccessOperationError(err error) error {
	switch {
	case errors.Is(err, dal.ErrServiceAccessOperationConflict):
		return errcode.WithData(errcode.CodeOpDenied, map[string]interface{}{"reason": "SERVICE_ACCESS_OPERATION_CONFLICT"})
	case errors.Is(err, dal.ErrServiceAccessResourceChanged):
		return errcode.WithData(errcode.CodeOpDenied, map[string]interface{}{"reason": "SERVICE_ACCESS_RESOURCE_CHANGED"})
	case errors.Is(err, dal.ErrServiceAccessOperationUnknown):
		failure := errcode.NewWithMessage(errcode.CodeDBError, "service access outcome unknown; query the original operation key before retry")
		failure.Data = map[string]interface{}{"reason": "SERVICE_ACCESS_OUTCOME_UNKNOWN"}
		return failure
	case errors.Is(err, gorm.ErrRecordNotFound):
		return errcode.New(errcode.CodeNotFound)
	default:
		return errcode.NewWithMessage(errcode.CodeDBError, "service access operation unavailable; retain the original key")
	}
}

func (*ServiceAccess) List(req *model.GetServiceAccessByPageReq, userClaims *utils.UserClaims) (map[string]interface{}, error) {
	if err := requireAccessClaims(userClaims); err != nil {
		return nil, err
	}
	total, list, err := dal.GetServiceAccessListByPage(req, userClaims.TenantID)
	listRsp := make(map[string]interface{})
	listRsp["total"] = total
	listRsp["list"] = list
	if err != nil {
		return listRsp, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}

	return listRsp, err
}

func (*ServiceAccess) Update(req *model.UpdateAccessReq, claims *utils.UserClaims) error {
	if err := requireAccessClaims(claims); err != nil {
		return err
	}
	if req == nil {
		return errcode.New(errcode.CodeParamError)
	}
	// 查询服务接入点信息
	serviceAccess, err := dal.GetServiceAccessByTenantID(req.ID, claims.TenantID)
	if err != nil {
		return accessLookupError(err)
	}
	updates := make(map[string]interface{})
	if req.Name != nil {
		updates["name"] = req.Name
	}
	if req.ServiceAccessConfig != nil {
		config := *req.ServiceAccessConfig
		if config == "" {
			config = "{}"
		}
		updates["service_access_config"] = config
	}
	if req.Voucher != nil {
		updates["voucher"] = req.Voucher
	}
	updates["update_at"] = time.Now().UTC()
	affected, err := dal.UpdateServiceAccess(req.ID, claims.TenantID, updates)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	if affected == 0 {
		return errcode.New(errcode.CodeNotFound)
	}
	if serviceAccess.Voucher != "" {
		// 查询服务地址
		_, host, err := dal.GetServicePluginHttpAddressByID(serviceAccess.ServicePluginID)
		if err != nil {
			return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
				"sql_error": err.Error(),
			})
		}
		dataMap := make(map[string]interface{})
		dataMap["service_access_id"] = req.ID
		// 将dataMap转json字符串
		dataBytes, err := json.Marshal(dataMap)
		if err != nil {
			return errcode.WithData(100004, map[string]interface{}{
				"error":     err.Error(),
				"data_type": fmt.Sprintf("%T", dataMap),
			})
		}
		// 通知服务插件
		logrus.Debug("发送通知给服务插件")

		rsp, err := http_client.Notification("1", string(dataBytes), host)
		if err != nil {
			if errors.Is(err, http_client.ErrNotificationNotSupported) {
				logrus.Warn("服务插件未实现可选的配置变更通知，继续完成接入点更新")
				return nil
			}
			return errcode.WithVars(105001, map[string]interface{}{
				"error": err.Error(),
			})
		}
		logrus.Debug("通知服务插件成功")
		logrus.Debug(string(rsp))
	}
	return nil
}

func (*ServiceAccess) Delete(id string, claims *utils.UserClaims) error {
	if err := requireAccessClaims(claims); err != nil {
		return err
	}
	if _, err := dal.GetServiceAccessByTenantID(id, claims.TenantID); err != nil {
		return accessLookupError(err)
	}
	// 查询是否还有未删除的设备
	devices, err := dal.GetServiceDeviceList(id)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	if len(devices) > 0 {
		return errcode.New(200064)
	}
	affected, err := dal.DeleteServiceAccess(id, claims.TenantID)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	if affected == 0 {
		return errcode.New(errcode.CodeNotFound)
	}
	return nil
}

func requireAccessClaims(claims *utils.UserClaims) error {
	if claims == nil || strings.TrimSpace(claims.ID) == "" || strings.TrimSpace(claims.TenantID) == "" {
		return errcode.New(errcode.CodeNoPermission)
	}
	return nil
}

func accessLookupError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errcode.New(errcode.CodeNotFound)
	}
	return errcode.WithData(errcode.CodeDBError, map[string]interface{}{"sql_error": err.Error()})
}

// GetVoucherForm
func (*ServiceAccess) GetVoucherForm(req *model.GetServiceAccessVoucherFormReq) (interface{}, error) {
	// 根据service_plugin_id获取插件服务信息http地址
	servicePlugin, httpAddress, err := dal.GetServicePluginHttpAddressByID(req.ServicePluginID)
	if err != nil {
		return nil, err
	}
	data, err := http_client.GetPluginFromConfigV2(httpAddress, servicePlugin.ServiceIdentifier, "", "SVCR")
	if err != nil {
		return nil, err
	}
	return data, nil
}

// GetServiceAccessDeviceList
func (*ServiceAccess) GetServiceAccessDeviceList(req *model.ServiceAccessDeviceListReq, userClaims *utils.UserClaims) (interface{}, error) {
	// 通过voucher获取service_plugin_id
	serviceAccess, err := dal.GetServiceAccessByVoucher(req.Voucher, userClaims.TenantID)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	// 根据service_plugin_id获取插件服务信息的http地址
	_, httpAddress, err := dal.GetServicePluginHttpAddressByID(serviceAccess.ServicePluginID)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	data, err := http_client.GetServiceAccessDeviceList(httpAddress, req.Voucher, strconv.Itoa(req.PageSize), strconv.Itoa(req.Page))
	if err != nil {
		return nil, errcode.NewWithMessage(105001, err.Error())
	}
	// 查询已绑定设备列表
	devices, err := dal.GetServiceDeviceList(serviceAccess.ID)
	if err != nil {
		return nil, err
	}
	for i, dataDevice := range data.List {
		for _, device := range devices {
			if matchesServiceDiscoveryDevice(serviceAccess, &device, dataDevice.DeviceNumber) {
				data.List[i].IsBind = true
				if device.DeviceConfigID != nil {
					data.List[i].DeviceConfigID = *device.DeviceConfigID
				}
			}
		}
	}
	return data, nil
}

// Match the same scoped canonical number generated by Device.CreateServiceAccessBatch
// when a legacy connector failed to preserve the external number in protocol_config.
// This is read-only display reconciliation, never a binding/authorization change.
func matchesServiceDiscoveryDevice(access *model.ServiceAccess, device *model.Device, external string) bool {
	if access == nil || device == nil || strings.TrimSpace(external) == "" || access.TenantID == "" || access.ID == "" || device.TenantID != access.TenantID || device.ServiceAccessID == nil || *device.ServiceAccessID != access.ID {
		return false
	}
	if device.DeviceNumber == external {
		return true
	}
	stored := serviceExternalDeviceNumber(device.ProtocolConfig)
	if stored != "" {
		return stored == external
	}
	return device.DeviceNumber == serviceDeviceNumber(access.TenantID, access.ID, external)
}
func serviceExternalDeviceNumber(protocolConfig *string) string {
	if protocolConfig == nil || *protocolConfig == "" {
		return ""
	}
	var config map[string]interface{}
	if err := json.Unmarshal([]byte(*protocolConfig), &config); err != nil {
		return ""
	}
	if number, ok := config["device_number"].(string); ok {
		return number
	}
	return ""
}

// 通过service_identifier获取插件服务信息
func (*ServiceAccess) GetPluginServiceAccessList(req *model.GetPluginServiceAccessListReq) (interface{}, error) {
	// 通过service_identifier获取插件服务信息
	servicePlugin, err := dal.GetServicePluginByServiceIdentifier(req.ServiceIdentifier)
	if err != nil {
		return nil, err
	}
	// 根据service_plugin_id获取服务接入点列表
	serviceAccessList, err := dal.GetServiceAccessListByServicePluginID(servicePlugin.ID)
	if err != nil {
		return nil, err
	}
	var serviceAccessMapList []map[string]interface{}

	// 遍历serviceAccessMap获取每个接入点的设备信息
	for _, serviceAccess := range serviceAccessList {
		// 获取设备列表
		devices, err := dal.GetServiceDeviceList(serviceAccess.ID)
		if err != nil {
			return nil, err
		}
		if len(devices) > 0 {
			serviceAccessMap := StructToMap(serviceAccess)
			serviceAccessMap["devices"] = devices
			serviceAccessMapList = append(serviceAccessMapList, serviceAccessMap)
		} else {
			serviceAccessMap := StructToMap(serviceAccess)
			serviceAccessMap["devices"] = []interface{}{}
			serviceAccessMapList = append(serviceAccessMapList, serviceAccessMap)
		}
	}
	return serviceAccessMapList, nil
}

// GetPluginServiceAccess
func (*ServiceAccess) GetPluginServiceAccess(req *model.GetPluginServiceAccessReq) (interface{}, error) {
	// 通过service_access_id获取服务接入点信息
	serviceAccess, err := dal.GetServiceAccessByID(req.ServiceAccessID)
	if err != nil {
		return nil, err
	}
	// 获取设备列表
	devices, err := dal.GetServiceDeviceList(serviceAccess.ID)
	if err != nil {
		return nil, err
	}
	serviceAccessMap := StructToMap(serviceAccess)
	serviceAccessMap["devices"] = devices
	return serviceAccessMap, nil
}
