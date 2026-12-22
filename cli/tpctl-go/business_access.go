package main

// Source: router/apps/{sys_user,role,casbin}.go and internal/model/*.http.go.
// Role assignment and permission replacement are separate operations. A PUT
// replaces the entire set, whereas POST adds to the existing associations.
func accessOps() []businessOp {
	const users = "/api/v1/user"
	const roles = "/api/v1/role"
	const userRoles = "/api/v1/casbin/user"
	const permissions = "/api/v1/casbin/function"
	const assignment = `{"user_id":"{userID}","roles_ids":["{roleID}"]}`
	const grant = `{"role_id":"{roleID}","functions_ids":["{functionID}"]}`
	return []businessOp{
		{Name: "user.list", Method: "GET", Path: users, Summary: "分页查询用户，状态 N 正常、F 冻结", Query: []string{"page", "page_size", "name", "email", "phone_number", "status", "organization", "activity_scope", "country", "province", "city"}},
		{Name: "user.selector", Method: "GET", Path: users + "/selector", Summary: "按名称查找用户候选项", Query: []string{"page", "page_size", "name"}},
		{Name: "user.get", Method: "GET", Path: users + "/:id", Summary: "按用户 ID 查询详情"},
		{Name: "user.create", Method: "POST", Path: users, Summary: "创建用户，密码由安全输入提供，userRoles 为角色 ID 数组", Required: []string{"email", "phone_number", "password"}, Example: `{"name":"机房值班员","email":"operator@example.invalid","phone_number":"{phoneNumber}","password":"{initialPassword}","userRoles":["{roleID}"]}`, Write: true},
		{Name: "user.update", Method: "PUT", Path: users, Summary: "更新用户资料或状态，先核对账号及完整角色集合", Required: []string{"id"}, Example: `{"id":"{userID}","name":"机房值班员","userRoles":["{roleID}"]}`, Write: true, Destructive: true},
		{Name: "user.delete", Method: "DELETE", Path: users + "/:id", Summary: "删除指定用户", Write: true, Destructive: true},
		{Name: "tenant.id", Method: "GET", Path: users + "/tenant/id", Summary: "读取当前身份所属租户 ID"},
		{Name: "tenant.statistics", Method: "GET", Path: users + "/tenant/statistics", Summary: "查询租户活跃与增长统计"},
		{Name: "role.list", Method: "GET", Path: roles, Summary: "按角色名称分页查询角色", Query: []string{"page", "page_size", "name"}},
		{Name: "role.create", Method: "POST", Path: roles, Summary: "创建角色", Required: []string{"name"}, Example: `{"name":"机房巡检","description":"查看环境监测数据"}`, Write: true},
		{Name: "role.update", Method: "PUT", Path: roles, Summary: "修改角色名称或描述", Required: []string{"id", "name"}, Example: `{"id":"{roleID}","name":"机房巡检"}`, Write: true},
		{Name: "role.delete", Method: "DELETE", Path: roles + "/:id", Summary: "删除指定角色", Write: true, Destructive: true},
		{Name: "permission.list", Method: "GET", Path: "/api/v1/sys_function", Summary: "读取系统功能目录，display 可设为 authentication", Query: []string{"display"}},
		{Name: "user.roles", Method: "GET", Path: userRoles, Query: []string{"user_id"}, Summary: "按 user_id 查询用户已绑定的角色"},
		{Name: "user.add-roles", Method: "POST", Path: userRoles, Summary: "为用户追加角色", Required: []string{"user_id", "roles_ids"}, Example: assignment, Write: true},
		{Name: "user.replace-roles", Method: "PUT", Path: userRoles, Summary: "替换用户的全部角色，先用 user roles 核对原集合", Required: []string{"user_id", "roles_ids"}, Example: assignment, Write: true, Destructive: true},
		{Name: "user.clear-roles", Method: "DELETE", Path: userRoles + "/:id", Summary: "按用户 ID 移除该用户的全部角色", Write: true, Destructive: true},
		{Name: "role.permissions", Method: "GET", Path: permissions, Query: []string{"role_id"}, Summary: "按 role_id 查询角色的功能权限"},
		{Name: "role.add-permissions", Method: "POST", Path: permissions, Summary: "为角色追加功能权限", Required: []string{"role_id", "functions_ids"}, Example: grant, Write: true},
		{Name: "role.replace-permissions", Method: "PUT", Path: permissions, Summary: "替换角色全部功能权限，先用 role permissions 核对原集合", Required: []string{"role_id", "functions_ids"}, Example: grant, Write: true, Destructive: true},
		{Name: "role.clear-permissions", Method: "DELETE", Path: permissions + "/:id", Summary: "按角色 ID 移除该角色的全部功能权限", Write: true, Destructive: true},
	}
}
