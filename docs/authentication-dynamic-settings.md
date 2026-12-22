# 登录与认证的动态配置

## 如何新增一个普通开关

系统仍以 sys_function.enable_flag 为真实开关值。sys_function_display 通过 function_name 关联 sys_function.name。每个开关使用唯一且稳定的 name。只有已实现业务判断的开关才会产生实际业务效果。已存在的开关只需登记展示记录。

以下仅用于独立测试库，在同一个事务中增加一项演示配置。使用系统管理员打开“系统管理 → 系统设置 → 登录与认证”，点击刷新即可查看。

```sql
BEGIN;
INSERT INTO sys_function (id, name, enable_flag, description)
VALUES ('example_login_rule', 'example_login_rule', 'disable', '演示登录规则');
INSERT INTO sys_function_display
(function_name, module, group_key, group_title, group_title_en, title, title_en,
 help_text, help_text_en, sort_order, visible, editable)
VALUES ('example_login_rule', 'authentication', 'session', '登录策略', 'Sign-in policy',
 '演示登录规则', 'Example sign-in rule', '只用于验证动态配置。', 'For testing only.', 25, TRUE, TRUE);
COMMIT;
```

同一 group_key 的项放在一组，沿用同一个组名。按 sort_order 从小到大排序，同序按名称排序。分组顺序及组名以该组排序第一项为准。内置登录方式位于普通分组之后、advanced 高级分组之前。新分组可自行定义 group_key。英文未填写时回退至中文。visible 和 editable 默认为 FALSE。已登记的隐藏项、只读项在后端也禁止切换。需要隐藏内置项时设置 visible 为 FALSE，不要删除展示配置，否则会回退到旧版内置定义。

## 数据与接口兼容

- PostgreSQL 使用认证组件增量迁移 auth/004_function_display.sql。MySQL 使用 mysql/019_function_display.sql。未修改任何既有迁移、原表结构或历史开关值。重复执行保留用户自定义标题和排序。
- GET /api/v1/sys_function 保留旧格式。管理页使用 ?display=authentication 获取可选的 display 对象。此查询沿用公开读取接口，文案中不得保存任何凭据或内部敏感信息。PUT /api/v1/sys_function/:id 仍仅限系统管理员，成功后重新读取状态。未登记展示信息的历史功能保留原接口行为。
- 旧库或旧后端返回无 display 时，前端按原来的三个平台配置兼容显示。旧版前端不识别展示范围，仍可能把全部开关显示出来，新增业务配置前先升级前后端。
- 账号密码为内置入口，不受普通开关控制。第三方登录继续使用独立的认证设置、凭据和校验流程。新增已有类型的登录来源使用页面“添加登录方式”。新的登录协议需要对应的实现。未完成的短信登录仍不展示。
