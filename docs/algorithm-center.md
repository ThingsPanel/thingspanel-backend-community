# 社区版设备算法

## 安装和配置

1. 租户管理员在「资源中心 → 算法 → 全部算法」安装。公开资源页可跳转到本地安装确认页。安装记录按租户隔离，不会启动采集。企业方案只能查看介绍。
2. 在设备模板的「算法」页添加默认配置，或者在单台设备的「算法」页添加独立配置。输入一个数值型遥测标识符，输出使用未被占用的 algo_ 前缀标识符。输入不能以 algo_ 开头。每个模板或设备对同一种算法可配置一次。
3. 设备按当前 device_config_id 继承。设备的同名算法配置整条优先，包括停用。恢复继承会删除设备覆盖项。修改或删除模板配置不删除独立配置。移除所有绑定后才能卸载。
4. 设备上报后查看「算法 → 运行日志」，每台设备保留最近 50 条。按处理顺序采样，窗口 3–100 个有效点，收满后每次产生一个值。修改配置会重新积累样本。跨进程新增绑定的活动设备索引最多缓存 10 秒。

| 算法 ID | 输入示例 | 输出 |
| --- | --- | --- |
| moving-average | 20、22、21 | 平均值 21 |
| trend | 10、12、14 | 线性回归下一点 16，适合等间隔采样 |
| anomaly | 19、21、25 | 1，最新值偏离前序均值超过三倍总体标准差，正常时为 0 |

结果作为数值型遥测进入存储和自动化。需要从物模型选择字段时，请先在模板中按相同标识符定义数值型输出。不会自动创建告警、修改现有规则或发送通知。

## 自研算法

当前采用可信 Go 源码扩展。把下例放到社区后端 internal/algorithm/delta.go，审核后编译、部署后端。所有副本需使用一致的版本。新算法自动进入本地目录，公开目录需要单独发布。请勿加载不受信任的二进制或脚本。

```go
package algorithm

import sdk "project/pkg/algorithmsdk"

func init() {
    err := sdk.Register(sdk.Algorithm{
        ID: "sample-delta", Name: "变化量", Version: "1.0.0",
        Description: "窗口末值减去首值",
    }, func(x []float64) (float64, error) {
        return x[len(x)-1] - x[0], nil
    })
    if err != nil { panic(err) }
}
```

计算函数在遥测处理过程中同步调用，入参从旧到新。仅进行本地、有界的数值计算，避免网络、磁盘访问和外部副作用。注册 ID 唯一，禁止覆盖已有算法。返回错误时记录日志，请勿在错误中包含敏感数据。

## 接口与验证

社区版新增 /api/v1/algorithms，使用原有登录会话。GET 根路径读取目录，POST /install、/uninstall 传 algorithm_id。GET /bindings 使用 scope（template 或 device）和 scope_id。POST /bindings 另传 algorithm_id、input_key、output_key、window、enabled。POST /remove 传作用范围和算法 ID。GET /logs 使用 device_id。租户取自登录身份。数据库启动时创建 algorithm_installs、algorithm_bindings、algorithm_windows、algorithm_runs 四张表。

这些接口不依赖企业版 /algo 服务，不会自动导入已有企业配置。资源中心分发的是平台内置能力的安装入口，未提供在线上传代码、支付或授权发放。

在隔离 PostgreSQL 实例设置 TEST_ALGORITHM_POSTGRES_DSN 和 TP_TELEMETRY_BROKER_TEST_DSN 后运行：

```sh
go test ./pkg/algorithmsdk ./internal/algorithm ./internal/api ./internal/storage -run 'Algorithm|WindowCalculations' -count=1
```

可选 Python 扩展示例见 [本机 sktime 漂移预测](sktime/README.md)。
