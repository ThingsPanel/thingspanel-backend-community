package dal

import (
	"project/internal/model"
	"project/internal/query"
)

func GetAllSysFunction() ([]*model.SysFunction, error) {
	data, err := query.SysFunction.Order(query.SysFunction.ID.Desc()).Find()
	return data, err
}
