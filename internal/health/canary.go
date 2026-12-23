package health

import (
	"context"
	"fmt"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Canary uses a separately provisioned device with a single numeric tp_probe field.
type Canary struct {
	Enabled                                bool
	Broker, User, Password, Tenant, Device string
	publish                                func(context.Context, int64) bool
}

func (p Canary) send(ctx context.Context, mark int64) bool {
	opts := mqtt.NewClientOptions().AddBroker(p.Broker).SetUsername(p.User).SetPassword(p.Password).
		SetClientID("tp-h-" + uuid.NewString()[:16]).SetCleanSession(true).SetAutoReconnect(false).
		SetConnectTimeout(2 * time.Second).SetWriteTimeout(2 * time.Second)
	client := mqtt.NewClient(opts)
	defer client.Disconnect(100)
	wait := func(t mqtt.Token) bool {
		select {
		case <-ctx.Done():
			return false
		case <-t.Done():
			return t.Error() == nil
		}
	}
	return wait(client.Connect()) && wait(client.Publish("devices/telemetry", 1, false, fmt.Sprintf(`{"tp_probe":%d}`, mark)))
}

func (p Canary) Check(ctx context.Context, db *gorm.DB) Item {
	if !p.Enabled {
		return item("canary", Unknown, "未启用专用设备探测")
	}
	if p.Tenant == "" || p.Device == "" || p.Broker == "" || p.User == "" {
		return item("canary", Unknown, "专用设备配置不完整")
	}
	if db == nil || ctx.Err() != nil {
		return item("canary", Unknown, "无法核对探测值")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	send := p.publish
	if send == nil {
		send = p.send
	}
	mark := time.Now().UnixMilli()
	if !send(ctx, mark) {
		return item("canary", Critical, "专用设备上报失败")
	}
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		var count int64
		err := db.WithContext(ctx).Table("telemetry_current_datas").Where("tenant_id=? AND device_id=? AND key=? AND number_v=?", p.Tenant, p.Device, "tp_probe", mark).Count(&count).Error
		if err != nil {
			return item("canary", Critical, "探测数据查询失败")
		}
		if count > 0 {
			return item("canary", OK, "本轮遥测已写入实时数据")
		}
		select {
		case <-ctx.Done():
			return item("canary", Critical, "未收到本轮探测值")
		case <-tick.C:
		}
	}
}
