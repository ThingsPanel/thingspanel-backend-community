package service

import (
	"context"
	"github.com/sirupsen/logrus"
	dal "project/internal/dal"
	model "project/internal/model"
	query "project/internal/query"
	common "project/pkg/common"
	"project/pkg/errcode"
)

type UsersService struct{}

// GetTenant
// @AUTHOR:zxq
// @DATE: 2024-03-04 11:04
// @DESCRIPTIONS: 租户数:租户总数&昨日新增&本月新增&月历史数据
func (*UsersService) GetTenant(ctx context.Context) (model.GetTenantRes, error) {
	var (
		list []*model.GetBoardUserListMonth
		data model.GetTenantRes

		user = query.User
		db   = dal.UserQuery{}
	)
	// 总数据 —— 仅统计 authority = TENANT_ADMIN 的用户
	total, err := db.CountByWhere(ctx, user.Authority.Eq("TENANT_ADMIN"))
	if err != nil {
		logrus.Error(ctx, "[GetTenant]Users data failed:", err)
		err = errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	// 昨日数据 —— 仅统计 TENANT_ADMIN
	yesterday, err := db.CountByWhere(ctx, user.Authority.Eq("TENANT_ADMIN"), user.CreatedAt.Gte(common.GetYesterdayBegin().UTC()))
	if err != nil {
		logrus.Error(ctx, "[GetTenant]Users data failed:", err)
		err = errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	// 月数据 —— 仅统计 TENANT_ADMIN
	month, err := db.CountByWhere(ctx, user.Authority.Eq("TENANT_ADMIN"), user.CreatedAt.Gte(common.GetMonthStart().UTC()))
	if err != nil {
		logrus.Error(ctx, "[GetTenant]Users data failed:", err)
		err = errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	// 历史数据 —— 仅统计 TENANT_ADMIN
	list = db.GroupByMonthCount(ctx, nil, true)

	if err != nil {
		logrus.Error(ctx, "[GetTenant]Users data failed:", err)
		return data, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}

	data = model.GetTenantRes{
		UserTotal:          total,
		UserAddedYesterday: yesterday,
		UserAddedMonth:     month,
		UserListMonth:      list,
	}
	return data, err
}

// GetTenantUserInfo
// @AUTHOR:zxq
// @DATE: 2024-03-04 11:04
// @DESCRIPTIONS: 租户用户下数据
func (*UsersService) GetTenantUserInfo(ctx context.Context, email string) (model.GetTenantRes, error) {
	var (
		err                     error
		total, yesterday, month int64
		list                    []*model.GetBoardUserListMonth
		data                    model.GetTenantRes

		user = query.User
		db   = dal.UserQuery{}
	)
	// 租户总数据
	total, err = db.CountByWhere(ctx, user.Email.Eq(email))
	if err != nil {
		logrus.Error(ctx, "[GetTenant]Users data failed:", err)
		err = errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	// 昨日数据
	yesterday, err = db.CountByWhere(ctx, user.CreatedAt.Gte(common.GetYesterdayBegin()), user.Email.Eq(email))
	if err != nil {
		logrus.Error(ctx, "[GetTenant]Users data failed:", err)
		err = errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	// 月数据
	month, err = db.CountByWhere(ctx, user.CreatedAt.Gte(common.GetMonthStart()), user.Email.Eq(email))
	if err != nil {
		logrus.Error(ctx, "[GetTenant]Users data failed:", err)
		err = errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}
	// 历史数据
	list = db.GroupByMonthCount(ctx, &email, false)

	if err != nil {
		logrus.Error(ctx, "[GetTenant]Users data failed:", err)
		return data, errcode.WithData(errcode.CodeDBError, map[string]interface{}{
			"sql_error": err.Error(),
		})
	}

	data = model.GetTenantRes{
		UserTotal:          total,
		UserAddedYesterday: yesterday,
		UserAddedMonth:     month,
		UserListMonth:      list,
	}
	return data, err
}

// GetTenantInfo
// @AUTHOR:zxq
// @DATE: 2024-03-04 11:04
// @DESCRIPTIONS: 租户个人信息
func (*UsersService) GetTenantInfo(ctx context.Context, email string) (interface{}, error) {
	user, err := dal.GetUsersByEmail(email)
	if err != nil {
		logrus.Error(ctx, "[GetTenantInfo]Users info failed:", err)
		return nil, errcode.WithData(101001, map[string]interface{}{
			"error": err.Error(),
		})
	}
	userWithAddress, err := dal.GetUserByIdWithAddress(user.ID)
	if err != nil {
		logrus.Error(ctx, "[GetTenantInfo]GetUserByIdWithAddress failed:", err)
		return nil, errcode.WithData(101001, map[string]interface{}{
			"error": err.Error(),
		})
	}
	return userWithAddress, nil
}
