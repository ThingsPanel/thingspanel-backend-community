package service

import (
	"project/pkg/global"
	"project/pkg/utils"
)

func accountTenant(id *string) string {
	if id == nil {
		return ""
	}
	return *id
}
func OwnsRoles(c *utils.UserClaims, ids ...string) bool {
	if !c.IsDirect() || (c.Authority != "SYS_ADMIN" && (c.Authority != "TENANT_ADMIN" || c.TenantID == "")) {
		return false
	}
	if len(ids) == 0 {
		return true
	}
	var n int64
	return global.DB.Table("roles").Where("COALESCE(tenant_id,'')=? AND id IN ?", c.TenantID, ids).Count(&n).Error == nil && n == int64(len(ids))
}
func CanAssignAccount(c *utils.UserClaims, id string, roles []string) bool {
	if !OwnsRoles(c, roles...) {
		return false
	}
	var n int64
	if c.Authority == "SYS_ADMIN" {
		if id == "" {
			return len(roles) == 0
		}
		return global.DB.Table("users").Where("id=? AND authority='TENANT_ADMIN'", id).Count(&n).Error == nil && n == 1 && len(roles) == 0
	}
	return false
}
