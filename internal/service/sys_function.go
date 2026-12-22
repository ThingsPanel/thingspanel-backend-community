package service

import (
	"errors"
	"project/internal/dal"
	"project/internal/functiondisplay"
	model "project/internal/model"
	"project/pkg/errcode"
	"project/pkg/global"
)

type SysFunction struct{}

type FunctionOption struct {
	*model.SysFunction
	Display *functiondisplay.Display `json:"display,omitempty"`
}

func (*SysFunction) GetSysFuncion(lang string, withDisplay bool) ([]FunctionOption, error) {
	data, err := dal.GetAllSysFunction()
	if err != nil {
		return nil, err
	}
	var displays map[string]*functiondisplay.Display
	if withDisplay {
		displays, err = functiondisplay.Load(global.DB)
		if err != nil {
			return nil, err
		}
	}
	out := make([]FunctionOption, 0, len(data))
	for _, v := range data {
		if v.Description != nil {
			description := global.ResponseHandler.ErrManager.GetMessageStr(*v.Description, lang)
			v.Description = &description
		}
		out = append(out, FunctionOption{v, displays[v.Name]})
	}
	return out, nil
}

func (*SysFunction) UpdateSysFuncion(id string) error {
	err := functiondisplay.Toggle(global.DB, id)
	if errors.Is(err, functiondisplay.ErrReadOnly) {
		return errcode.WithData(errcode.CodeParamError, map[string]interface{}{"msg": "function is read-only"})
	}
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{"msg": "failed to update function"})
	}
	return nil
}
