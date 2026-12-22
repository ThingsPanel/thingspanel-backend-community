CREATE TABLE IF NOT EXISTS sys_function_display (
    function_name VARCHAR(50) PRIMARY KEY,
    module VARCHAR(64) NOT NULL,
    group_key VARCHAR(64) NOT NULL,
    group_title VARCHAR(100) NOT NULL,
    group_title_en VARCHAR(100) NOT NULL DEFAULT '',
    title VARCHAR(150) NOT NULL,
    title_en VARCHAR(150) NOT NULL DEFAULT '',
    help_text VARCHAR(500) NOT NULL DEFAULT '',
    help_text_en VARCHAR(500) NOT NULL DEFAULT '',
    sort_order INTEGER NOT NULL DEFAULT 100,
    visible BOOLEAN NOT NULL DEFAULT FALSE,
    editable BOOLEAN NOT NULL DEFAULT FALSE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin
-- @@
INSERT INTO sys_function_display
(function_name, module, group_key, group_title, group_title_en, title, title_en, help_text, help_text_en, sort_order, visible, editable)
VALUES
('enable_reg', 'authentication', 'registration', '注册设置', 'Registration', '允许用户自助注册租户', 'Allow tenant self-registration', '访客验证邮箱并填写手机号后，可创建独立租户并成为管理员。', 'Visitors can verify their email and provide a phone number to create and administer a new tenant.', 10, TRUE, TRUE),
('shared_account', 'authentication', 'session', '登录策略', 'Sign-in policy', '允许同一账号多端同时登录', 'Allow concurrent sessions', '关闭后，同一账号再次登录时会替换上一次单端登录会话。', 'When disabled, signing in replaces the previous single-device session.', 20, TRUE, TRUE),
('frontend_res', 'authentication', 'advanced', '高级设置', 'Advanced', '密码传输加密（RSA）', 'Encrypt passwords before submission (RSA)', '浏览器在提交前加密密码。开启前请确认登录和注册客户端均支持 RSA，否则用户可能无法登录或注册。', 'Check that sign-in and registration clients support RSA before enabling password encryption.', 90, TRUE, TRUE),
('use_captcha', 'authentication', 'session', '登录策略', 'Sign-in policy', '短信验证码登录', 'SMS sign-in', '', '', 30, FALSE, FALSE)
ON DUPLICATE KEY UPDATE function_name = function_name
