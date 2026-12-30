-- Exact source SQL group and relation definitions; migration sql/31.sql run separately.
CREATE TABLE public."groups" (
	id varchar(36) NOT NULL,
	parent_id varchar(36) NULL DEFAULT 0, -- 默认0是父分组
	tier int4 NOT NULL DEFAULT 1, -- 层级 从1开始
	"name" varchar(255) NOT NULL, -- 分组名称
	description varchar(255) NULL, -- 描述
	created_at timestamptz(6) NOT NULL, -- 创建时间
	updated_at timestamptz(6) NOT NULL, -- 更新时间
	remark varchar(255) NULL,
	tenant_id varchar(36) NOT NULL, -- 租户id
	CONSTRAINT groups_pkey PRIMARY KEY (id)
);
CREATE TABLE public.r_group_device (
	group_id varchar(36) NOT NULL,
	device_id varchar(36) NOT NULL,
	tenant_id varchar(36) NOT NULL,
	CONSTRAINT r_group_device_group_id_device_id_key UNIQUE (group_id, device_id),
	CONSTRAINT fk_group_device FOREIGN KEY (group_id) REFERENCES public."groups"(id) ON DELETE CASCADE,
	CONSTRAINT fk_group_device_2 FOREIGN KEY (device_id) REFERENCES public.devices(id) ON DELETE CASCADE
);
-- ✅2025/6/17 设备表增加上次离线时间字段
ALTER TABLE public.devices
ADD COLUMN last_offline_time timestamptz(6) NULL;
COMMENT ON COLUMN public.devices.last_offline_time IS '上次离线时间';

