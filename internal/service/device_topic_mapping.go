package service

import (
	"context"
	"errors"
	"fmt"
	"github.com/ThingsPanel/thingspanel-common-components/pkg/devicemodel"

	dal "project/internal/dal"
	model "project/internal/model"
	"project/internal/query"
	"project/pkg/errcode"
	global "project/pkg/global"
	utils "project/pkg/utils"

	"github.com/redis/go-redis/v9"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

type DeviceTopicMapping struct{}

func mappingError(code int) func(string) error {
	return func(msg string) error { return errcode.NewWithMessage(code, msg) }
}

var topicMappings = devicemodel.Mappings{
	Owner: func(ctx context.Context, id string) (string, error) {
		cfg, err := query.DeviceConfig.WithContext(ctx).Where(query.DeviceConfig.ID.Eq(id)).First()
		if err != nil {
			return "", err
		}
		return cfg.TenantID, nil
	},
	IsMissing:          func(err error) bool { return errors.Is(err, gorm.ErrRecordNotFound) },
	TopicMappingExists: dal.TopicMappingExists,
	Insert: func(row *devicemodel.DeviceTopicMapping) error {
		return dal.CreateDeviceTopicMapping((*model.DeviceTopicMapping)(row))
	},
	List: func(ctx context.Context, req *devicemodel.ListDeviceTopicMappingReq) ([]*devicemodel.DeviceTopicMapping, int64, error) {
		rows, count, err := dal.ListDeviceTopicMappings(ctx, (*model.ListDeviceTopicMappingReq)(req))
		if err != nil {
			return nil, 0, err
		}
		result := make([]*devicemodel.DeviceTopicMapping, len(rows))
		for i, row := range rows {
			result[i] = (*devicemodel.DeviceTopicMapping)(row)
		}
		return result, count, nil
	},
	ByID: func(ctx context.Context, id int64) (*devicemodel.DeviceTopicMapping, error) {
		row, err := dal.GetDeviceTopicMappingByID(ctx, id)
		return (*devicemodel.DeviceTopicMapping)(row), err
	},
	UpdateByID:   dal.UpdateDeviceTopicMappingByID,
	DeleteByID:   dal.DeleteDeviceTopicMappingByID,
	Invalidate:   invalidateTopicMappingCache,
	Log:          func(err error) { logrus.Error(err) },
	NotFound:     mappingError(errcode.CodeNotFound),
	NoPermission: mappingError(errcode.CodeNoPermission),
	ParamError:   mappingError(errcode.CodeParamError),
	DBError:      fieldError(errcode.CodeDBError, "sql_error"),
	CacheError:   fieldError(errcode.CodeCacheError, "cache_error"),
}

func (*DeviceTopicMapping) CreateDeviceTopicMapping(req *model.CreateDeviceTopicMappingReq, claims *utils.UserClaims) (model.DeviceTopicMapping, error) {
	row, err := topicMappings.CreateDeviceTopicMapping((*devicemodel.CreateDeviceTopicMappingReq)(req), claims.TenantID)
	return model.DeviceTopicMapping(row), err
}
func (*DeviceTopicMapping) ListDeviceTopicMappings(req *model.ListDeviceTopicMappingReq, claims *utils.UserClaims) (devicemodel.MappingList, error) {
	return topicMappings.ListDeviceTopicMappings((*devicemodel.ListDeviceTopicMappingReq)(req), claims.TenantID)
}
func (*DeviceTopicMapping) UpdateDeviceTopicMapping(id string, req *model.UpdateDeviceTopicMappingReq, claims *utils.UserClaims) (model.DeviceTopicMapping, error) {
	row, err := topicMappings.UpdateDeviceTopicMapping(id, (*devicemodel.UpdateDeviceTopicMappingReq)(req), claims.TenantID)
	return model.DeviceTopicMapping(row), err
}
func (*DeviceTopicMapping) DeleteDeviceTopicMapping(id string, claims *utils.UserClaims) error {
	return topicMappings.DeleteDeviceTopicMapping(id, claims.TenantID)
}

// 说明：删除设备主题转换缓存
func invalidateTopicMappingCache(ctx context.Context, deviceConfigID string) error {
	if global.REDIS == nil {
		return fmt.Errorf("redis client not initialized")
	}
	keys := []string{
		fmt.Sprintf("tp:topicmap:up:%s", deviceConfigID),
		fmt.Sprintf("tp:topicmap:down:%s", deviceConfigID),
		fmt.Sprintf("tp:topicmap:downrev:%s", deviceConfigID),
	}
	if err := global.REDIS.Del(ctx, keys...).Err(); err != nil && !errors.Is(err, redis.Nil) {
		return err
	}
	return nil
}
