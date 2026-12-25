package api

import (
	dal "project/internal/dal"
	"project/internal/service"
	"project/pkg/errcode"
	"project/pkg/utils"

	"project/pkg/endpoint"
)

type SysFunctionApi struct{}

// /api/v1/sys_function GET
func (*SysFunctionApi) HandleSysFcuntion(c *endpoint.Call) {
	lang := c.GetHeader("Accept-Language")
	date, err := service.GroupApp.SysFunction.GetSysFuncion(lang, c.Query("display") == "authentication")
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", date)
}

// /api/v1/sys_function/{function_id} PUT
func (*SysFunctionApi) UpdateSysFcuntion(c *endpoint.Call) {
	var userClaims = c.MustGet("claims").(*utils.UserClaims)
	if userClaims.Authority != dal.SYS_ADMIN {
		c.Error(errcode.WithData(errcode.CodeParamError, map[string]interface{}{
			"authority": "authority is not sys admin",
		}))
		return
	}
	id := c.Param("id")
	err := service.GroupApp.SysFunction.UpdateSysFuncion(id)
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", nil)
}
