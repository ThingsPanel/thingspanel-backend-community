package service

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/go-basic/uuid"
	"github.com/sirupsen/logrus"
	dal "project/internal/dal"
	model "project/internal/model"
	"project/pkg/errcode"
	utils "project/pkg/utils"
	"strings"
	"time"
)

type User struct{}

// @description  创建用户
func (u *User) CreateUser(createUserReq *model.CreateUserReq, claims *utils.UserClaims) error {
	// 检查手机号是否重复
	if exists, err := dal.CheckPhoneNumberExists(createUserReq.PhoneNumber); err != nil {
		return err
	} else if exists {
		return errcode.New(errcode.CodePhoneDuplicated)
	}

	user := model.User{}
	// uuid生成用户id
	user.ID = uuid.New()
	user.Name = createUserReq.Name
	user.PhoneNumber = createUserReq.PhoneNumber
	user.Email = createUserReq.Email
	user.Status = StringPtr("N")
	user.Remark = createUserReq.Remark

	// 新增扩展字段
	user.Organization = createUserReq.Organization
	user.Timezone = createUserReq.Timezone
	user.DefaultLanguage = createUserReq.DefaultLanguage

	// 其他信息
	if createUserReq.AdditionalInfo == nil {
		user.AdditionalInfo = StringPtr("{}")
	} else {
		var js map[string]interface{}
		if err := json.Unmarshal(*createUserReq.AdditionalInfo, &js); err != nil {
			return errcode.WithData(errcode.CodeSystemError, map[string]interface{}{
				"error": fmt.Sprintf("Failed to unmarshal AdditionalInfo: %v", err),
			})
		}
		user.AdditionalInfo = StringPtr(string(*createUserReq.AdditionalInfo))
	}
	// 判断用户权限
	switch claims.Authority {
	case "SYS_ADMIN": // 系统管理员创建租户管理员
		user.Authority = StringPtr("TENANT_ADMIN")
		user.TenantID = StringPtr(strings.Split(uuid.New(), "-")[0])
	case "TENANT_ADMIN": // 租户管理员创建租户用户
		user.Authority = StringPtr("TENANT_USER")
		a, err := u.GetUserById(claims.ID)
		if err != nil {
			logrus.Error(err)
			return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
				"error":    err.Error(),
				"admin_id": claims.ID,
			})
		}
		user.TenantID = a.TenantID
	default:
		// 权限不足
		return errcode.WithVars(errcode.CodeNoPermission, map[string]interface{}{
			"required_role": "SYS_ADMIN or TENANT_ADMIN",
			"current_role":  claims.Authority,
		})
	}
	t := time.Now().UTC()
	user.CreatedAt = &t
	user.UpdatedAt = &t
	user.PasswordLastUpdated = &t

	// 验证密码格式
	if len(createUserReq.Password) < 6 {
		return errcode.New(200040) // 密码格式错误
	}

	// 生成密码
	hashedPassword := utils.BcryptHash(createUserReq.Password)
	if hashedPassword == "" {
		return errcode.WithData(errcode.CodeDecryptError, map[string]interface{}{
			"error": "Failed to hash password",
		})
	}
	user.Password = hashedPassword

	// 创建用户和地址（使用事务）
	err := dal.CreateUserWithAddress(&user, createUserReq.Address)
	if err != nil {
		logrus.Error(err)
		if strings.Contains(err.Error(), "users_un") {
			return errcode.New(200008) // 用户邮箱已注册
		}
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":      err.Error(),
			"user_email": user.Email,
		})
	}

	// 如果是创建租户管理员，则给租户新增一个默认的首页看板
	if claims.Authority == "SYS_ADMIN" {
		err = dal.BoardQuery{}.CreateDefaultBoard(context.Background(), *user.TenantID)
		if err != nil {
			logrus.Error(err)
		}
	}

	// 绑定角色
	if len(createUserReq.RoleIDs) > 0 {
		ok := GroupApp.Casbin.AddRolesToUser(user.ID, createUserReq.RoleIDs)
		if !ok {
			logrus.Error("Failed to add roles to user")
			return errcode.WithData(errcode.CodeSystemError, map[string]interface{}{
				"error":    "Failed to add roles to user",
				"user_id":  user.ID,
				"role_ids": createUserReq.RoleIDs,
			})
		}
	}
	return err
}

// @description  通过id获取用户信息
func (*User) GetUserById(id string) (*model.User, error) {
	user, err := dal.GetUsersById(id)
	if err != nil {
		return nil, err
	}
	return user, nil
}

// @description  分页获取用户列表
func (*User) GetUserListByPage(userListReq *model.UserListReq, claims *utils.UserClaims) (map[string]interface{}, error) {
	total, list, err := dal.GetUserListByPage(userListReq, claims)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"operation": "query_user",
			"error":     err.Error(),
		})
	}
	userListRspMap := make(map[string]interface{})
	userListRspMap["total"] = total
	userListRspMap["list"] = list
	return userListRspMap, nil
}

func (*User) GetTenantStatistics(ctx context.Context, claims *utils.UserClaims) (*model.TenantStatisticsRes, error) {
	if claims.Authority != dal.SYS_ADMIN {
		return nil, errcode.New(errcode.CodeNoPermission)
	}

	now := time.Now()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	tomorrowStart := todayStart.AddDate(0, 0, 1)
	last7Start := todayStart.AddDate(0, 0, -6)
	last30Start := todayStart.AddDate(0, 0, -29)

	summary, revisit, err := dal.GetTenantStatisticsSummary(
		ctx,
		todayStart,
		tomorrowStart,
		last7Start,
		last30Start,
	)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"operation": "query_tenant_statistics_summary",
			"error":     err.Error(),
		})
	}

	cumulativeTotal, err := dal.GetTenantCountBefore(ctx, last30Start)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"operation": "query_tenant_statistics_baseline",
			"error":     err.Error(),
		})
	}

	dailyCounts, err := dal.GetTenantDailyNewCounts(ctx, last30Start, tomorrowStart)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"operation": "query_tenant_daily_growth",
			"error":     err.Error(),
		})
	}

	trend := make([]model.TenantDailyGrowthRes, 0, 30)
	for day := last30Start; day.Before(tomorrowStart); day = day.AddDate(0, 0, 1) {
		date := day.Format("2006-01-02")
		newTotal := dailyCounts[date]
		cumulativeTotal += newTotal
		trend = append(trend, model.TenantDailyGrowthRes{
			Date:            date,
			NewTotal:        newTotal,
			CumulativeTotal: cumulativeTotal,
		})
	}

	return &model.TenantStatisticsRes{
		Summary: summary,
		Revisit: revisit,
		Trend:   trend,
	}, nil
}

// @description  修改用户信息
func (*User) UpdateUser(updateUserReq *model.UpdateUserReq, claims *utils.UserClaims) error {
	// 检查手机号是否重复
	if updateUserReq.PhoneNumber != nil && *updateUserReq.PhoneNumber != "" {
		if exists, err := dal.CheckPhoneNumberExists(*updateUserReq.PhoneNumber, updateUserReq.ID); err != nil {
			return err
		} else if exists {
			return errcode.New(errcode.CodePhoneDuplicated)
		}
	}

	// 密码不能小于6位，如果等于空则不修改密码
	if updateUserReq.Password != nil {
		if len(*updateUserReq.Password) == 0 {
			updateUserReq.Password = nil
		} else if len(*updateUserReq.Password) < 6 {
			return errcode.New(200040) // 密码格式错误
		}
	}

	user, err := dal.GetUsersById(updateUserReq.ID)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":   err.Error(),
			"user_id": updateUserReq.ID,
		})
	}

	// 判断用户权限，租户管理员和租户用户不能修改其他租户的信息
	if claims.Authority == "TENANT_ADMIN" || claims.Authority == "TENANT_USER" {
		if *user.TenantID != claims.TenantID {
			return errcode.New(errcode.CodeNoPermission) // 无访问权限
		}

		// 租户管理员不能修改自己的状态
		if claims.Authority == "TENANT_ADMIN" && *user.Authority == "TENANT_ADMIN" && updateUserReq.Status != nil && *user.Status != *updateUserReq.Status {
			return errcode.New(errcode.CodeOpDenied) // 操作被拒绝
		}
	}

	t := time.Now().UTC()
	// 密码更新处理
	if updateUserReq.Password != nil {
		hashedPassword := utils.BcryptHash(*updateUserReq.Password)
		if hashedPassword == "" {
			return errcode.New(errcode.CodeDecryptError) // 密码加密失败
		}
		user.Password = hashedPassword
		user.PasswordLastUpdated = &t
	}

	user.UpdatedAt = &t
	user.Name = updateUserReq.Name
	if updateUserReq.PhoneNumber != nil {
		user.PhoneNumber = *updateUserReq.PhoneNumber
	}
	user.AdditionalInfo = updateUserReq.AdditionalInfo
	revokeSessions := updateUserReq.Password != nil || updateUserReq.RoleIDs != nil ||
		(updateUserReq.Status != nil && (user.Status == nil || *user.Status != *updateUserReq.Status))
	user.Status = updateUserReq.Status
	user.Remark = updateUserReq.Remark

	// 更新新增的扩展字段
	user.Organization = updateUserReq.Organization
	user.Timezone = updateUserReq.Timezone
	user.DefaultLanguage = updateUserReq.DefaultLanguage

	// 更新用户和地址信息（使用事务）
	err = dal.UpdateUserWithAddress(user, updateUserReq.Address, updateUserReq.Password != nil, revokeSessions)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":   err.Error(),
			"user_id": claims.ID,
		})
	}

	// 修改角色
	if updateUserReq.RoleIDs != nil {
		// 先删除原有角色
		GroupApp.Casbin.RemoveUserAndRole(updateUserReq.ID)
		// 绑定新角色
		if len(updateUserReq.RoleIDs) > 0 {
			ok := GroupApp.Casbin.AddRolesToUser(updateUserReq.ID, updateUserReq.RoleIDs)
			if !ok {
				return errcode.WithData(errcode.CodeSystemError, map[string]interface{}{
					"error":    "Failed to update user roles",
					"user_id":  updateUserReq.ID,
					"role_ids": updateUserReq.RoleIDs,
				})
			}
		}
	}

	return nil
}

// @description  删除用户
func (*User) DeleteUser(id string, claims *utils.UserClaims) error {
	// 获取用户信息
	user, err := dal.GetUsersById(id)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":   err.Error(),
			"user_id": id,
		})
	}

	// 判断用户权限，租户管理员和租户用户不能修改其他租户的信息
	if claims.Authority == "TENANT_ADMIN" || claims.Authority == "TENANT_USER" {
		// 检查租户权限
		if *user.TenantID != claims.TenantID {
			return errcode.WithVars(errcode.CodeNoPermission, map[string]interface{}{
				"required_tenant": *user.TenantID,
				"current_tenant":  claims.TenantID,
				"operation":       "delete_user",
			})
		}

		// 租户管理员不能删除自己
		// if claims.Authority == "TENANT_ADMIN" && *user.Authority == "TENANT_ADMIN" {
		// 	return errcode.WithVars(errcode.CodeOpDenied, map[string]interface{}{
		// 		"reason":  "cannot_delete_self",
		// 		"user_id": id,
		// 	})
		// }
	}

	// 不能删除系统管理员
	if *user.Authority == "SYS_ADMIN" {
		return errcode.WithVars(errcode.CodeOpDenied, map[string]interface{}{
			"reason":  "cannot_delete_sys_admin",
			"user_id": id,
		})
	}

	// 删除用户
	err = dal.DeleteUsersById(id)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":     err.Error(),
			"user_id":   id,
			"operation": "delete_user",
		})
	}

	return nil
}

// 获取用户信息
func (*User) GetUser(id string, claims *utils.UserClaims) (interface{}, error) {
	// 获取用户和地址信息
	userWithAddress, err := dal.GetUserByIdWithAddress(id)
	if err != nil {
		// 数据库错误处理
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":   err.Error(),
			"user_id": id,
		})
	}

	// 权限检查
	if claims.Authority == "TENANT_ADMIN" || claims.Authority == "TENANT_USER" {
		if tenantID, ok := userWithAddress["tenant_id"]; ok && tenantID != nil {
			if tenantIDStr, ok := tenantID.(*string); ok && tenantIDStr != nil && *tenantIDStr != claims.TenantID {
				return nil, errcode.WithVars(errcode.CodeNoPermission, map[string]interface{}{
					"required_tenant": *tenantIDStr,
					"current_tenant":  claims.TenantID,
					"user_authority":  claims.Authority,
				})
			}
		}
	}

	return userWithAddress, nil
}

// 根据租户ID查询租户信息
func (u *User) GetTenantInfo(tenantID string) (*model.User, error) {
	tenant, err := dal.GetTenantsById(tenantID)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":     err.Error(),
			"tenant_id": tenantID,
		})
	}
	return tenant, nil
}

// @description 更新用户地址信息
func (u *User) UpdateUserAddress(userID string, updateAddressReq *model.UpdateUserAddressReq, claims *utils.UserClaims) error {
	// 首先验证用户是否存在
	user, err := dal.GetUsersById(userID)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":   err.Error(),
			"user_id": userID,
		})
	}

	// 权限检查：租户管理员和租户用户不能修改其他租户的用户地址
	if claims.Authority == "TENANT_ADMIN" || claims.Authority == "TENANT_USER" {
		if *user.TenantID != claims.TenantID {
			return errcode.WithVars(errcode.CodeNoPermission, map[string]interface{}{
				"required_tenant": *user.TenantID,
				"current_tenant":  claims.TenantID,
				"operation":       "update_user_address",
			})
		}
	}

	// 更新地址信息
	err = dal.UpdateUserAddressOnly(userID, updateAddressReq)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":     err.Error(),
			"user_id":   userID,
			"operation": "update_user_address",
		})
	}

	return nil
}

// GetUserSelector 获取用户选择器列表（租户管理员 + 租户用户）
func (*User) GetUserSelector(req *model.UserSelectorReq, claims *utils.UserClaims) (map[string]interface{}, error) {
	total, list, err := dal.GetUserSelector(req, claims.TenantID)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"operation": "get_user_selector",
			"error":     err.Error(),
		})
	}

	result := make(map[string]interface{})
	result["total"] = total
	result["list"] = list
	return result, nil
}
