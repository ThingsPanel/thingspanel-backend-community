-- Fixture only: unrelated referenced ID tables minimal, original devices DDL and exact service-access FK migration.
CREATE TABLE public.device_configs(id varchar(36) PRIMARY KEY);
CREATE TABLE public.products(id varchar(36) PRIMARY KEY);
CREATE TABLE public.devices (
	id varchar(36) NOT NULL, -- Id
	"name" varchar(255) NULL, -- 设备名称
	voucher varchar(500) NOT NULL DEFAULT ''::character varying, -- 凭证
	tenant_id varchar(36) NOT NULL DEFAULT ''::character varying, -- 租户id，外键，删除时阻止
	is_enabled varchar(36) NOT NULL DEFAULT ''::character varying, -- 启用/禁用 enabled-启用 disabled-禁用 默认禁用，激活后默认启用
	activate_flag varchar(36) NOT NULL DEFAULT ''::character varying, -- 激活标志inactive-未激活 active-已激活
	created_at timestamptz(6) NULL, -- 创建时间
	update_at timestamptz(6) NULL, -- 更新时间
	device_number varchar(36) NOT NULL DEFAULT ''::character varying, -- 设备编号 没送默认和token一样
	product_id varchar(36) NULL, -- 产品id 外键，删除时阻止
	parent_id varchar(36) NULL, -- 子设备的网关id
	protocol varchar(36) NULL, -- 通讯协议
	"label" varchar(255) NULL, -- 标签 单标签，英文逗号隔开
	"location" varchar(100) NULL, -- 地理位置
	sub_device_addr varchar(36) NULL, -- 子设备地址
	current_version varchar(36) NULL, -- 当前固件版本
	additional_info json NULL DEFAULT '{}'::json, -- 其他信息 阈值、图片等
	protocol_config json NULL DEFAULT '{}'::json, -- 协议表单配置
	remark1 varchar(255) NULL,
	remark2 varchar(255) NULL,
	remark3 varchar(255) NULL,
	device_config_id varchar(36) NULL, -- 设备配置id（外键）¶
	batch_number varchar(500) NULL, -- 批次编号¶
	activate_at timestamptz(6) NULL, -- 激活日期
	is_online int2 NOT NULL DEFAULT 0, -- 是否在线 1-在线 0-离线
	access_way varchar(10) NULL, -- 接入方式A-通过协议 B通过服务
	description varchar(500) NULL, -- 描述
	CONSTRAINT device_pkey PRIMARY KEY (id),
	CONSTRAINT devices_unique UNIQUE (device_number),
	CONSTRAINT devices_unique_1 UNIQUE (voucher),
	CONSTRAINT fk_device_config_id FOREIGN KEY (device_config_id) REFERENCES public.device_configs(id) ON DELETE RESTRICT,
	CONSTRAINT fk_product_id FOREIGN KEY (product_id) REFERENCES public.products(id) ON DELETE RESTRICT
);
ALTER TABLE public.devices ADD service_access_id varchar(36) NULL;
ALTER TABLE public.devices ADD CONSTRAINT devices_service_access_fk FOREIGN KEY (service_access_id) REFERENCES public.service_access(id) ON DELETE RESTRICT;
