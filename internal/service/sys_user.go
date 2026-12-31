package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"project/pkg/common"
	"project/pkg/errcode"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/ThingsPanel/thingspanel-backend-community/pkg/relational"
	"project/initialize"
	dal "project/internal/dal"
	"project/internal/logic"
	model "project/internal/model"
	query "project/internal/query"
	global "project/pkg/global"
	utils "project/pkg/utils"

	"github.com/go-basic/uuid"
	"github.com/sirupsen/logrus"
	"github.com/spf13/viper"
)

type User struct{}

// @description  创建用户
func (u *User) CreateUser(createUserReq *model.CreateUserReq, claims *utils.UserClaims) error {
	if !claims.IsDirect() || !CanAssignAccount(claims, "", createUserReq.RoleIDs) {
		return errcode.New(errcode.CodeNoPermission)
	}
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
	default:
		// 权限不足
		return errcode.WithVars(errcode.CodeNoPermission, map[string]interface{}{
			"required_role": "SYS_ADMIN",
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

// @description  用户登录
func (u *User) Login(ctx context.Context, loginReq *model.LoginReq) (*model.LoginRsp, error) {
	// 通过邮箱获取用户信息
	user, version, err := dal.LoginAccount(ctx, loginReq.Email)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// 用户不存在,返回用户模块的业务错误
			return nil, errcode.New(errcode.CodeInvalidAuth)
		}
		// 数据库操作失败,返回系统级数据库错误
		return nil, errcode.New(errcode.CodeDBError)
	}
	// 是否加密配置
	if logic.UserIsEncrypt(ctx) {
		password, err := initialize.DecryptPassword(loginReq.Password)
		if err != nil {
			return nil, errcode.New(errcode.CodeDecryptError)
		}
		passwords := strings.TrimSuffix(string(password), loginReq.Salt)
		loginReq.Password = passwords
	}
	// 对比密码
	if user.Authority == nil || user.Status == nil {
		return nil, errcode.New(errcode.CodeInvalidAuth)
	}
	if !utils.BcryptCheck(loginReq.Password, user.Password) {
		return nil, errcode.New(errcode.CodeInvalidAuth)
	}

	// 判断用户状态
	if *user.Status != "N" {
		return nil, errcode.New(errcode.CodeUserDisabled)
	}

	logrsp, err := u.issueLogin(user, version)
	if err != nil {
		return nil, err
	}

	// 更新登录时间
	err = dal.UserQuery{}.UpdateLastVisitTime(ctx, user.ID)
	if err != nil {
		return nil, err
	}

	return logrsp, nil
}

// UserLoginAfter
// @description 用户登录后token获取保存
func (u *User) UserLoginAfter(user *model.User) (*model.LoginRsp, error) {
	if user == nil || user.Authority == nil {
		return nil, errcode.New(errcode.CodeInvalidAuth)
	}
	v, err := dal.SessionVersion(context.Background(), user.ID, accountTenant(user.TenantID), *user.Authority)
	if err != nil {
		return nil, errcode.New(errcode.CodeInvalidAuth)
	}
	return u.issueLogin(user, v)
}
func (*User) issueLogin(user *model.User, version int64) (*model.LoginRsp, error) {
	if os.Getenv("TP_AUTH_OWNER") == "encore" {
		return nil, errors.New("legacy session writer is retired")
	}
	key := strings.TrimSpace(viper.GetString("jwt.key"))
	if key == "" {
		return nil, errcode.WithData(errcode.CodeTokenGenerateError, map[string]interface{}{
			"error": "jwt.key is empty",
			"email": user.Email,
		})
	}
	// 生成token
	jwt := utils.NewJWT([]byte(key))
	claims := utils.UserClaims{
		DirectSession: true, AuthVersion: version,
		ID:         user.ID,
		Email:      user.Email,
		Authority:  *user.Authority,
		CreateTime: time.Now().UTC(),
		TenantID:   accountTenant(user.TenantID),
	}
	token, err := jwt.GenerateToken(claims)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeTokenGenerateError, map[string]interface{}{
			"error": err.Error(),
			"email": user.Email,
		})
	}
	timeout := viper.GetInt("session.timeout")
	reset_on_request := viper.GetBool("session.reset_on_request")
	if reset_on_request {
		if timeout == 0 {
			// 过期时间为1小时
			timeout = 60
		}
	}
	if global.REDIS == nil {
		return nil, errcode.WithData(errcode.CodeTokenSaveError, map[string]interface{}{
			"error": "redis client is not initialized",
			"email": user.Email,
		})
	}
	// 保存token到redis
	if err := global.REDIS.Set(context.Background(), token, "1", time.Duration(timeout)*time.Minute).Err(); err != nil {
		return nil, errcode.WithData(errcode.CodeTokenSaveError, map[string]interface{}{
			"error": err.Error(),
			"email": user.Email,
		})
	}
	// 禁止共享token，这里永久存储账号和token的关系，是可以保证一个账号只能在一个地方登录
	if !logic.UserIsShare(context.Background()) {
		oldToken, err := global.REDIS.Get(context.Background(), user.Email+"_token").Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			return nil, errcode.WithData(errcode.CodeTokenSaveError, map[string]interface{}{
				"error": err.Error(),
				"email": user.Email,
			})
		}
		if oldToken != "" {
			if err := global.REDIS.Del(context.Background(), oldToken, dal.AppPushSessionKey(oldToken)).Err(); err != nil && !errors.Is(err, redis.Nil) {
				return nil, errcode.WithData(errcode.CodeTokenSaveError, map[string]interface{}{
					"error": err.Error(),
					"email": user.Email,
				})
			}
		}
		if err := global.REDIS.Set(context.Background(), user.Email+"_token", token, 0).Err(); err != nil {
			return nil, errcode.WithData(errcode.CodeTokenSaveError, map[string]interface{}{
				"error": err.Error(),
				"email": user.Email,
			})
		}
	}

	loginRsp := &model.LoginRsp{
		Token:     &token,
		ExpiresIn: int64(timeout * 60), // 转换为秒数
	}
	return loginRsp, nil
}

// @description 退出登录
func (*User) Logout(token string) error {
	if err := global.REDIS.Del(context.Background(), token, dal.AppPushSessionKey(token)).Err(); err != nil {
		return errcode.New(errcode.CodeTokenDeleteError)
	}
	return nil
}

// @description 刷新token
func (*User) RefreshToken(userClaims *utils.UserClaims) (*model.LoginRsp, error) {
	if userClaims == nil || userClaims.ExpiresAt <= time.Now().Unix() || !dal.SessionCurrent(context.Background(), userClaims) {
		return nil, errcode.New(errcode.CodeInvalidAuth)
	}
	if global.REDIS == nil {
		return nil, errcode.New(errcode.CodeTokenSaveError)
	}
	if os.Getenv("TP_AUTH_OWNER") == "encore" {
		return nil, errors.New("legacy session writer is retired")
	}
	// 通过邮箱获取用户信息
	user, err := dal.GetUsersByEmail(userClaims.Email)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"operation": "query_user",
			"email":     userClaims.Email,
			"error":     err.Error(),
		})
	}

	// 判断用户状态
	if *user.Status != "N" {
		return nil, errcode.New(errcode.CodeUserDisabled)
	}

	key := viper.GetString("jwt.key")
	// 生成token
	jwt := utils.NewJWT([]byte(key))
	if user.ID != userClaims.ID || user.Authority == nil || *user.Authority != userClaims.Authority || accountTenant(user.TenantID) != userClaims.TenantID {
		return nil, errcode.New(errcode.CodeNoPermission)
	}
	claims := utils.UserClaims{
		DirectSession: userClaims.IsDirect(), Delegated: userClaims.Delegated, ActorID: userClaims.ActorID, ActorVersion: userClaims.ActorVersion, AuthVersion: userClaims.AuthVersion,
		ID:         user.ID,
		Email:      user.Email,
		Authority:  *user.Authority,
		CreateTime: time.Now().UTC(),
		TenantID:   accountTenant(user.TenantID),
	}
	token, err := jwt.GenerateToken(claims)
	if err != nil {
		return nil, errcode.New(errcode.CodeTokenGenerateError)
	}

	if err := global.REDIS.Set(context.Background(), token, "1", 24*7*time.Hour).Err(); err != nil {
		return nil, errcode.New(errcode.CodeTokenSaveError)
	}

	loginRsp := &model.LoginRsp{
		Token:     &token,
		ExpiresIn: int64(24 * 7 * time.Hour.Seconds()),
	}
	return loginRsp, nil
}

// @description 发送验证码
func (*User) GetVerificationCode(email, isRegister string) error {
	user, err := dal.GetUsersByEmail(email)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		logrus.Error(err)
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"operation": "query_user",
			"email":     email,
			"error":     err.Error(),
		})
	}

	// 邮箱验证相关错误应归类到用户模块
	switch {
	case user == nil && isRegister != "1":
		return errcode.New(errcode.CodeEmailNotFound) // 用户邮箱不存在
	case user != nil && isRegister == "1":
		return errcode.New(200008) // 新增: 用户邮箱已注册
	}

	verificationCode, err := common.GenerateNumericCode(6)
	if err != nil {
		return errcode.WithData(200009, map[string]interface{}{ // 新增: 验证码生成失败
			"email": email,
		})
	}

	send, err := newVerificationSender()
	if err != nil {
		return errcode.New(200010)
	}
	const validity = 5 * time.Minute
	expiresAt := time.Now().UTC().Add(validity)
	err = global.REDIS.Set(context.Background(), email+"_code", verificationCode, validity).Err()
	if err != nil {
		return errcode.WithData(errcode.CodeCacheError, map[string]interface{}{
			"operation": "save_verification_code",
			"email":     email,
			"error":     err.Error(),
		})
	}

	if err = send(context.Background(), email, verificationCode, isRegister == "1", expiresAt); err != nil {
		return errcode.New(200010)
	}
	return nil
}

// @description ResetPassword By VerifyCode and Email
func (*User) ResetPassword(ctx context.Context, resetPasswordReq *model.ResetPasswordReq) error {
	if err := utils.ValidatePassword(resetPasswordReq.Password); err != nil {
		return err
	}

	verificationCode, err := global.REDIS.Get(context.Background(), resetPasswordReq.Email+"_code").Result()
	if err != nil {
		return errcode.New(200011) // 验证码已过期
	}
	if verificationCode != resetPasswordReq.VerifyCode {
		return errcode.New(200012) // 验证码错误
	}

	var (
		db   = dal.UserQuery{}
		user = query.User
	)
	info, err := db.First(ctx, user.Email.Eq(resetPasswordReq.Email))
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"operation": "query_user",
			"email":     resetPasswordReq.Email,
			"error":     err.Error(),
		})
	}
	t := time.Now().UTC()
	info.PasswordLastUpdated = &t
	info.Password = utils.BcryptHash(resetPasswordReq.Password)
	if err = db.UpdateByEmail(ctx, info, user.Password, user.PasswordLastUpdated); err != nil {
		logrus.Error(ctx, "[ResetPasswordByCode]Update Users info failed:", err)
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"operation": "update_password",
			"email":     resetPasswordReq.Email,
			"error":     err.Error(),
		})
	}
	return nil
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
	if !claims.IsDirect() || updateUserReq.ID == "" || !CanAssignAccount(claims, updateUserReq.ID, updateUserReq.RoleIDs) {
		return errcode.New(errcode.CodeNoPermission)
	}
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
	user.Status = updateUserReq.Status
	user.Remark = updateUserReq.Remark

	// 更新新增的扩展字段
	user.Organization = updateUserReq.Organization
	user.Timezone = updateUserReq.Timezone
	user.DefaultLanguage = updateUserReq.DefaultLanguage

	// 更新用户和地址信息（使用事务）
	err = dal.UpdateUserWithAddress(user, updateUserReq.Address)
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
	if !claims.IsDirect() || id == "" || !CanAssignAccount(claims, id, nil) {
		return errcode.New(errcode.CodeNoPermission)
	}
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

// 获取用户详细信息
func (*User) GetUserDetail(claims *utils.UserClaims) (interface{}, error) {
	userWithAddress, err := dal.GetUserByIdWithAddress(claims.ID)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":   err.Error(),
			"user_id": claims.ID,
		})
	}
	return userWithAddress, nil
}

// @description 修改用户信息（只能修改自己）
func (*User) UpdateUserInfo(ctx context.Context, updateUserReq *model.UpdateUserInfoReq, claims *utils.UserClaims) error {
	if claims == nil || updateUserReq.ID != claims.ID || (updateUserReq.Password != nil && !claims.IsDirect()) {
		return errcode.New(errcode.CodeNoPermission)
	}

	user, err := dal.GetUsersById(claims.ID)
	if err != nil {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":   err.Error(),
			"user_id": claims.ID,
		})
	}

	// 限制用户只能修改自己的信息
	if user.ID != claims.ID {
		return errcode.WithVars(errcode.CodeNoPermission, map[string]interface{}{
			"reason":  "cannot_update_other_user_info",
			"user_id": claims.ID,
		})
	}

	// 是否加密配置
	if updateUserReq.Password != nil && logic.UserIsEncrypt(ctx) {
		password, err := initialize.DecryptPassword(*updateUserReq.Password)
		if err != nil {
			return errcode.WithData(errcode.CodeDecryptError, map[string]interface{}{
				"error": err.Error(),
			})
		}
		passwords := strings.TrimSuffix(string(password), updateUserReq.Salt)
		*updateUserReq.Password = passwords
	}

	// 处理修改密码的情况
	if updateUserReq.Password != nil {
		updateUserReq.Password = StringPtr(utils.BcryptHash(*updateUserReq.Password))
	}

	r, err := dal.UpdateUserInfoByIdPersonal(user.ID, updateUserReq)
	if r == 0 {
		return errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":   err.Error(),
			"user_id": claims.ID,
		})
	}
	return err
}

// @description SuperAdmin Become Other admin
func (*User) TransformUser(transformUserReq *model.TransformUserReq, claims *utils.UserClaims) (*model.LoginRsp, error) {
	if !claims.IsDirect() {
		return nil, errcode.New(errcode.CodeNoPermission)
	}
	if os.Getenv("TP_AUTH_OWNER") == "encore" {
		return nil, errors.New("legacy session writer is retired")
	}
	// 权限检查
	if claims.Authority != "SYS_ADMIN" && claims.Authority != "TENANT_ADMIN" {
		return nil, errcode.WithVars(errcode.CodeNoPermission, map[string]interface{}{
			"required_authority": "SYS_ADMIN",
			"current_authority":  claims.Authority,
		})
	}

	// 获取目标用户信息
	becomeUser, err := dal.GetUsersById(transformUserReq.BecomeUserID)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"error":   err.Error(),
			"user_id": transformUserReq.BecomeUserID,
		})
	}

	if claims.Authority == "TENANT_ADMIN" {
		if becomeUser.TenantID == nil ||
			*becomeUser.TenantID != claims.TenantID ||
			becomeUser.Authority == nil ||
			*becomeUser.Authority == "SYS_ADMIN" {
			return nil, errcode.New(errcode.CodeNoPermission)
		}
	}

	// 检查用户状态
	if *becomeUser.Status != "N" {
		return nil, errcode.WithVars(errcode.CodeUserDisabled, map[string]interface{}{
			"user_id":         becomeUser.ID,
			"current_status":  *becomeUser.Status,
			"required_status": "N",
		})
	}

	// 获取JWT密钥
	key := viper.GetString("jwt.key")
	if key == "" {
		return nil, errcode.New(errcode.CodeSystemError)
	}

	// 生成用户Claims
	if becomeUser.Authority == nil || !dal.SessionCurrent(context.Background(), claims) {
		return nil, errcode.New(errcode.CodeInvalidAuth)
	}
	version, versionErr := dal.SessionVersion(context.Background(), becomeUser.ID, accountTenant(becomeUser.TenantID), *becomeUser.Authority)
	if versionErr != nil {
		return nil, errcode.New(errcode.CodeInvalidAuth)
	}
	becomeUserClaims := utils.UserClaims{AuthVersion: version, ActorVersion: claims.AuthVersion,
		Delegated: true, ActorID: claims.ID,
		ID:         becomeUser.ID,
		Email:      becomeUser.Email,
		Authority:  *becomeUser.Authority,
		CreateTime: time.Now().UTC(),
		TenantID:   accountTenant(becomeUser.TenantID),
	}

	// 生成token
	jwt := utils.NewJWT([]byte(key))
	token, err := jwt.GenerateToken(becomeUserClaims)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeTokenGenerateError, map[string]interface{}{
			"error":   err.Error(),
			"user_id": becomeUser.ID,
		})
	}

	// 保存token到Redis
	err = global.REDIS.Set(context.Background(), token, "1", 24*7*time.Hour).Err()
	if err != nil {
		return nil, errcode.WithData(errcode.CodeTokenSaveError, map[string]interface{}{
			"error":   err.Error(),
			"user_id": becomeUser.ID,
		})
	}

	// 返回登录响应
	loginRsp := &model.LoginRsp{
		Token:     &token,
		ExpiresIn: int64(24 * 7 * time.Hour.Seconds()),
	}

	return loginRsp, nil
}

// EmailRegister 邮箱注册
func (u *User) EmailRegister(ctx context.Context, req *model.EmailRegisterReq) (*model.LoginRsp, error) {
	// 检查手机号是否重复
	phoneNumber := fmt.Sprintf("%s %s", req.PhonePrefix, req.PhoneNumber)
	if exists, err := dal.CheckPhoneNumberExists(phoneNumber); err != nil {
		return nil, err
	} else if exists {
		return nil, errcode.New(errcode.CodePhoneDuplicated)
	}

	// 密码格式校验
	if err := utils.ValidatePassword(req.Password); err != nil {
		return nil, err
	}

	// 验证码校验
	verificationCode, err := global.REDIS.Get(context.Background(), req.Email+"_code").Result()
	if err != nil {
		return nil, errcode.New(200011) // 验证码已过期
	}
	if verificationCode != req.VerifyCode {
		return nil, errcode.New(200012) // 验证码错误
	}

	// 密码一致性校验
	if req.ConfirmPassword != nil && *req.ConfirmPassword != req.Password {
		return nil, errcode.New(200041) // 两次输入的密码不一致
	}

	// 验证邮箱是否已注册
	user, err := dal.GetUsersByEmail(req.Email)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"operation": "query_user",
			"email":     req.Email,
			"error":     err.Error(),
		})
	}
	if user != nil {
		return nil, errcode.New(200008) // 邮箱已注册
	}

	// 密码加密处理
	if logic.UserIsEncrypt(ctx) {
		if req.Salt == nil {
			return nil, errcode.New(200042) // 加密盐值为空
		}
		password, err := initialize.DecryptPassword(req.Password)
		if err != nil {
			return nil, errcode.New(200043) // 密码解密失败
		}
		passwords := strings.TrimSuffix(string(password), *req.Salt)
		req.Password = passwords
	}

	// bcrypt加密密码
	req.Password = utils.BcryptHash(req.Password)

	now := time.Now().UTC()
	tenantID, err := common.GenerateRandomString(8)
	if err != nil {
		logrus.Error("生成租户ID失败", err)
		return nil, errcode.New(errcode.CodeSystemError)
	}

	// 构建用户信息
	userInfo := &model.User{
		ID:                  uuid.New(),
		Name:                &req.Email,
		PhoneNumber:         fmt.Sprintf("%s %s", req.PhonePrefix, req.PhoneNumber),
		Email:               req.Email,
		Status:              StringPtr("N"),
		Authority:           StringPtr("TENANT_ADMIN"),
		Password:            req.Password,
		TenantID:            StringPtr(tenantID),
		Remark:              StringPtr(now.Add(365 * 24 * time.Hour).String()),
		CreatedAt:           &now,
		UpdatedAt:           &now,
		PasswordLastUpdated: &now,
	}

	// 创建用户
	if err = dal.CreateUsers(userInfo); err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"operation": "create_user",
			"email":     req.Email,
			"error":     err.Error(),
		})
	}

	// 给租户新增一个默认的首页看板
	err = dal.BoardQuery{}.CreateDefaultBoard(ctx, tenantID)
	if err != nil {
		return nil, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"operation": "create_default_board",
			"tenant_id": tenantID,
			"error":     err.Error(),
		})
	}

	return u.UserLoginAfter(userInfo)
}

// 通过用户手机号获取用户邮箱
func (u *User) GetUserEmailByPhoneNumber(phoneNumber string) (string, error) {
	// 查询用户信息
	user, err := dal.GetUsersByPhoneNumber(phoneNumber)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", errcode.New(200013)
		}
		return "", errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"message": "get_user_by_phone_number",
			"error":   err.Error(),
		})
	}
	return user.Email, nil
}

// CheckSysAdminExists 检查是否存在超管账号
func (u *User) CheckSysAdminExists() (bool, error) {
	users := query.User
	userList, err := users.Where(users.Authority.Eq("SYS_ADMIN")).Find()
	if err != nil {
		return false, err
	}
	return len(userList) > 0, nil
}

// GetTenantSetupState 获取首次安装/注册态
func (u *User) GetTenantSetupState() (*model.TenantSetupStateRsp, error) {
	hasAdmin, err := u.CheckSysAdminExists()
	if err != nil {
		return nil, err
	}

	baseURL := strings.TrimRight(viper.GetString("market.base_url"), "/")
	marketRegisterURL := ""
	if baseURL != "" {
		marketRegisterURL = baseURL + "/register"
	}

	entry := "login"
	if !hasAdmin {
		entry = "register"
	}

	return &model.TenantSetupStateRsp{
		HasAdmin:          hasAdmin,
		Entry:             entry,
		MarketBaseURL:     baseURL,
		MarketRegisterURL: marketRegisterURL,
	}, nil
}

// InitSuperAdmin 首次安装本地超管初始化。
// 旧版市场回流字段仅保留请求兼容，不再作为初始化前置条件。
func (u *User) InitSuperAdmin(ctx context.Context, req *model.SuperAdminInitReq) (*model.LoginRsp, error) {
	requestEmail := strings.TrimSpace(req.Email)

	if req.ConfirmPassword != "" && req.Password != req.ConfirmPassword {
		return nil, errcode.New(200041)
	}

	// 初始化完成后快速拒绝，避免未鉴权接口重复执行密码哈希等昂贵操作。
	hasAdmin, err := u.CheckSysAdminExists()
	if err != nil {
		return nil, errcode.WithData(errcode.CodeLocalInitCreateUserFail, map[string]interface{}{
			"operation": "query_sys_admin",
			"email":     requestEmail,
			"error":     err.Error(),
		})
	}
	if hasAdmin {
		return nil, errcode.New(errcode.CodeSuperAdminAlreadyInitialized)
	}

	// 密码格式校验
	if err := utils.ValidatePassword(req.Password); err != nil {
		return nil, err
	}

	// bcrypt 加密密码
	hashedPassword := utils.BcryptHash(req.Password)

	now := time.Now().UTC()

	// 构建超管用户信息
	userInfo := &model.User{
		ID:                  uuid.New(),
		Name:                &requestEmail,
		Email:               requestEmail,
		Status:              StringPtr("N"),
		Authority:           StringPtr("SYS_ADMIN"), // 超管权限
		Password:            hashedPassword,
		TenantID:            StringPtr(""),
		CreatedAt:           &now,
		UpdatedAt:           &now,
		PasswordLastUpdated: &now,
	}

	var (
		alreadyInitialized bool
		emailAlreadyExists bool
		operation          = "initialize"
	)

	// 该接口未鉴权，只允许首次安装调用。事务级锁避免并发请求创建多个 SYS_ADMIN。
	err = global.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		operation = "lock_initialization"
		if err := relational.LockTx(tx.Statement.Context, tx, "thingspanel_super_admin_init"); err != nil {
			return err
		}

		operation = "query_sys_admin"
		var existingAdmin model.User
		err := tx.Where("authority = ?", dal.SYS_ADMIN).
			Order("created_at ASC").
			First(&existingAdmin).Error
		if err == nil {
			alreadyInitialized = true
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		operation = "query_user"
		var existingUser model.User
		err = tx.Where("email = ?", requestEmail).First(&existingUser).Error
		if err == nil {
			emailAlreadyExists = true
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		operation = "create_user"
		if err = tx.Create(userInfo).Error; err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		return nil, errcode.WithData(errcode.CodeLocalInitCreateUserFail, map[string]interface{}{
			"operation": operation,
			"email":     requestEmail,
			"error":     err.Error(),
		})
	}
	if alreadyInitialized {
		return nil, errcode.New(errcode.CodeSuperAdminAlreadyInitialized)
	}
	if emailAlreadyExists {
		return nil, errcode.New(200008)
	}

	loginRsp, err := u.UserLoginAfter(userInfo)
	if err != nil {
		errorData := map[string]interface{}{
			"email": requestEmail,
		}
		if codeErr, ok := err.(*errcode.Error); ok {
			errorData["cause_code"] = codeErr.Code
			if codeErr.Data != nil {
				errorData["cause_data"] = codeErr.Data
			}
		} else {
			errorData["error"] = err.Error()
		}
		return nil, errcode.WithData(errcode.CodeLocalInitLoginFail, errorData)
	}

	return loginRsp, nil
}

// MarketRegister 兼容旧接口命名，语义等同于本地超管初始化。
func (u *User) MarketRegister(ctx context.Context, req *model.MarketRegisterReq) (*model.LoginRsp, error) {
	return u.InitSuperAdmin(ctx, req)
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
	if claims == nil || userID == "" || (claims.ID != userID && !CanAssignAccount(claims, userID, nil)) {
		return errcode.New(errcode.CodeNoPermission)
	}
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
