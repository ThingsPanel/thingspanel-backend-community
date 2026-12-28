// /initialize/croninit/cron.go
package croninit

import (
	"project/internal/service"

	"github.com/robfig/cron"
	"github.com/sirupsen/logrus"
)

var c = cron.New()

// 定义任务初始化
func CronInit() {
	// 初始化设备统计定时任务
	InitDeviceStatsCron(c)
	// 每天凌晨2点执行数据清理
	c.AddFunc("0 2 * * *", func() {
		logrus.Debug("【定时任务】系统数据清理任务开始：")
		service.GroupApp.CleanSystemDataByCron()
	})

	// 每天凌晨1点执行脚本
	c.AddFunc("0 1 * * *", func() {
		logrus.Debug("【定时任务】每天凌晨1点执行脚本任务开始：")
		service.GroupApp.RunScript()
	})
	c.Start()
}
