package service

import (
	"context"

	"github.com/ThingsPanel/thingspanel-common-components/pkg/devicemodel"
	"project/internal/dal"
	model "project/internal/model"
	"project/internal/query"
	"project/pkg/constant"
	"project/pkg/errcode"
	utils "project/pkg/utils"

	"github.com/sirupsen/logrus"

	"github.com/go-basic/uuid"
)

type DeviceModel struct{}

func modelWrite[T, R any](convert func(T) R, save func(*R) error) func(T) (any, error) {
	return func(input T) (any, error) {
		row := convert(input)
		if err := save(&row); err != nil {
			return nil, err
		}
		return row, nil
	}
}
func fieldError(code int, key string) func(string) error {
	return func(msg string) error { return errcode.WithData(code, map[string]interface{}{key: msg}) }
}

var modelFields = devicemodel.Fields{
	NewID: uuid.New, Invalid: fieldError(errcode.CodeParamError, "param_err"), Duplicate: fieldError(208001, "param_err"), Database: fieldError(errcode.CodeDBError, "sql_error"),
	Telemetry: devicemodel.FieldStore[devicemodel.Reading]{
		Exists: dal.CheckTelemetryDataIdentifierExists,
		Create: modelWrite(func(row devicemodel.Reading) model.DeviceModelTelemetry { return model.DeviceModelTelemetry(row) }, dal.CreateDeviceModelTelemetry),
		Update: modelWrite(func(row devicemodel.Reading) model.DeviceModelTelemetry { return model.DeviceModelTelemetry(row) }, dal.UpdateDeviceModelTelemetry),
		Delete: dal.DeleteDeviceModelTelemetry,
	},
	Attribute: devicemodel.FieldStore[devicemodel.Reading]{
		Exists: dal.CheckAttributeDataIdentifierExists,
		Create: modelWrite(func(row devicemodel.Reading) model.DeviceModelAttribute { return model.DeviceModelAttribute(row) }, dal.CreateDeviceModelAttribute),
		Update: modelWrite(func(row devicemodel.Reading) model.DeviceModelAttribute { return model.DeviceModelAttribute(row) }, dal.UpdateDeviceModelAttribute),
		Delete: dal.DeleteDeviceModelAttribute,
	},
	Event: devicemodel.FieldStore[devicemodel.Action]{
		Exists: dal.CheckEventDataIdentifierExists,
		Create: modelWrite(func(row devicemodel.Action) model.DeviceModelEvent { return model.DeviceModelEvent(row) }, dal.CreateDeviceModelEvent),
		Update: modelWrite(func(row devicemodel.Action) model.DeviceModelEvent { return model.DeviceModelEvent(row) }, dal.UpdateDeviceModelEvent),
		Delete: dal.DeleteDeviceModelEvent,
	},
	Command: devicemodel.FieldStore[devicemodel.Action]{
		Exists: dal.CheckCommandDataIdentifierExists,
		Create: modelWrite(func(row devicemodel.Action) model.DeviceModelCommand { return model.DeviceModelCommand(row) }, dal.CreateDeviceModelCommand),
		Update: modelWrite(func(row devicemodel.Action) model.DeviceModelCommand { return model.DeviceModelCommand(row) }, dal.UpdateDeviceModelCommand),
		Delete: dal.DeleteDeviceModelCommand,
	},
}

func (*DeviceModel) CreateDeviceModelGeneral(req model.CreateDeviceModelReq, what string, claims *utils.UserClaims) (interface{}, error) {
	return modelFields.Create(devicemodel.CreateDeviceModelReq(req), what, claims.TenantID)
}
func (*DeviceModel) CreateDeviceModelGeneralV2(req model.CreateDeviceModelV2Req, what string, claims *utils.UserClaims) (interface{}, error) {
	return modelFields.CreateAction(devicemodel.CreateDeviceModelV2Req(req), what, claims.TenantID)
}
func (*DeviceModel) DeleteDeviceModelGeneral(id string, what string, _ *utils.UserClaims) (err error) {
	return modelFields.Delete(id, what)
}
func (*DeviceModel) UpdateDeviceModelGeneral(req model.UpdateDeviceModelReq, what string, claims *utils.UserClaims) (interface{}, error) {
	return modelFields.Update(devicemodel.UpdateDeviceModelReq(req), what, claims.TenantID)
}
func (*DeviceModel) UpdateDeviceModelGeneralV2(req model.UpdateDeviceModelV2Req, what string, claims *utils.UserClaims) (interface{}, error) {
	return modelFields.UpdateAction(devicemodel.UpdateDeviceModelV2Req(req), what, claims.TenantID)
}
func (*DeviceModel) GetDeviceModelListByPageGeneral(req model.GetDeviceModelListByPageReq, what string, claims *utils.UserClaims) (interface{}, error) {
	return modelFields.List(devicemodel.Pages{
		Telemetry: func() (int64, any, error) { return dal.GetDeviceModelTelemetryListByPage(req, claims.TenantID) },
		Attribute: func() (int64, any, error) { return dal.GetDeviceModelAttributesListByPage(req, claims.TenantID) },
		Event:     func() (int64, any, error) { return dal.GetDeviceModelEventsListByPage(req, claims.TenantID) },
		Command:   func() (int64, any, error) { return dal.GetDeviceModelCommandsListByPage(req, claims.TenantID) },
	}, what)
}
func modelOption(field devicemodel.Reading, choices []model.EnumItem) *model.Options {
	return &model.Options{Key: field.DataIdentifier, Label: field.DataName, DataType: field.DataType, Enum: choices}
}

func (*DeviceModel) GetModelSourceAT(ctx context.Context, param *model.ParamID) ([]model.GetModelSourceATRes, error) {
	telemetry, err := dal.DeviceModelTelemetryQuery{}.Find(ctx, query.DeviceModelTelemetry.DeviceTemplateID.Eq(param.ID))
	if err != nil {
		logrus.Error(ctx, "[GetModelSourceAT]telemetryList failed:", err)
	}
	attributes, err := dal.DeviceModelAttributeQuery{}.Find(ctx, query.DeviceModelAttribute.DeviceTemplateID.Eq(param.ID))
	if err != nil {
		logrus.Error(ctx, "[GetModelSourceAT]attributeList failed:", err)
	}
	return []model.GetModelSourceATRes{
		{DataSourceTypeRes: string(constant.TelemetrySource), Options: devicemodel.SourceOptions(telemetry, func(row *model.DeviceModelTelemetry) *devicemodel.Reading { return (*devicemodel.Reading)(row) }, modelOption)},
		{DataSourceTypeRes: string(constant.AttributeSource), Options: devicemodel.SourceOptions(attributes, func(row *model.DeviceModelAttribute) *devicemodel.Reading { return (*devicemodel.Reading)(row) }, modelOption)},
	}, err
}

var modelControls = devicemodel.Controls{
	NewID: uuid.New,
	InvalidStatus: func(value string) error {
		return errcode.WithData(errcode.CodeParamError, map[string]interface{}{"param": "enable_status", "value": value, "valid": []string{"enable", "disable"}})
	},
	Database: fieldError(errcode.CodeDBError, "sql_error"),
	SaveCommand: func(row *devicemodel.CustomCommand) error {
		return dal.CreateDeviceModelCustomCommand((*model.DeviceModelCustomCommand)(row))
	},
	SaveControl: func(row *devicemodel.CustomControl) error {
		return dal.CreateDeviceModelCustomControl((*model.DeviceModelCustomControl)(row))
	},
	EditCommand: func(row *devicemodel.CustomCommand) error {
		_, err := dal.UpdateDeviceModelCustomCommand((*model.DeviceModelCustomCommand)(row))
		return err
	},
	EditControl: func(row *devicemodel.CustomControl) error {
		_, err := dal.UpdateDeviceModelCustomControl((*model.DeviceModelCustomControl)(row))
		return err
	},
}

func (*DeviceModel) CreateDeviceModelCustomCommands(req model.CreateDeviceModelCustomCommandReq, claims *utils.UserClaims) error {
	return modelControls.CreateCommand(devicemodel.CreateDeviceModelCustomCommandReq(req), claims.TenantID)
}

func (*DeviceModel) DeleteDeviceModelCustomCommands(id string) error {
	return modelControls.Result(dal.DeleteDeviceModelCustomCommandById(id))
}

func (*DeviceModel) UpdateDeviceModelCustomCommands(req model.UpdateDeviceModelCustomCommandReq) error {
	return modelControls.UpdateCommand(devicemodel.UpdateDeviceModelCustomCommandReq(req))
}

func (*DeviceModel) GetDeviceModelCustomCommandsByPage(req model.GetDeviceModelListByPageReq, claims *utils.UserClaims) (map[string]interface{}, error) {
	return modelControls.Page(dal.GetDeviceModelCustomCommandsByPage(req, claims.TenantID))
}

func (*DeviceModel) GetDeviceModelCustomCommandsByDeviceId(deviceId string, claims *utils.UserClaims) ([]*model.DeviceModelCustomCommand, error) {
	data, err := dal.GetDeviceModelCustomCommandsByDeviceId(deviceId, claims.TenantID)
	if err != nil {
		return nil, modelControls.Result(err)
	}
	return data, nil
}

func (*DeviceModel) CreateDeviceModelCustomControl(req model.CreateDeviceModelCustomControlReq, claims *utils.UserClaims) error {
	return modelControls.CreateControl(devicemodel.CreateDeviceModelCustomControlReq(req), claims.TenantID)
}

func (*DeviceModel) DeleteDeviceModelCustomControl(id string) error {
	return modelControls.Result(dal.DeleteDeviceModelCustomControlById(id))
}

func (*DeviceModel) UpdateDeviceModelCustomControl(req model.UpdateDeviceModelCustomControlReq) error {
	return modelControls.UpdateControl(devicemodel.UpdateDeviceModelCustomControlReq(req))
}

func (*DeviceModel) GetDeviceModelCustomControlByPage(req model.GetDeviceModelListByPageReq, claims *utils.UserClaims) (map[string]interface{}, error) {
	return modelControls.Page(dal.GetDeviceModelCustomControlByPage(req, claims.TenantID))
}
