# 通知插件发布

在 notification-adapters 目录执行 `go build -o /tmp/notifyctl ./cmd/notifyctl`。开发者和市场管理员在各自环境生成 Ed25519 签名密钥，严禁把私钥放在安装包、下载目录、镜像、代码仓库或日志中。公钥文件是 32 字节原始数据。仓库的 catalog/catalog-root.pub 是候选环境信任根，部署前要与门户同一公钥的 Base64 表示及运营方离线保管的私钥核对。切换根密钥需要同步更新两个信任点并重新签发目录，当前不支持自动更换根。

## 开发者

实现 sdk.Plugin，读取 NOTIFICATION_PLUGIN_LISTEN 和 NOTIFICATION_PLUGIN_TOKEN，用 sdk.NewHandler 提供 HTTP v1 服务。使用 CGO_ENABLED=0 构建 Linux 可执行文件。容器无持久写权限，只有 /tmp 可暂存。模板见 cmd/notifyctl/testdata/simulation.go，示例只接受模拟账号。一般插件使用独立私有仓库，只提交二进制和签名元数据。

entry.json 示例

```json
{
  "pluginId":"vendor.robot","pluginVersion":"1.0.0","name":"值班机器人",
  "channel":"im","summary":"发送到账号绑定的值班群","instructions":["填写账号","校验并启用"],
  "ui":{
    "recipient":{"fixed":{"kind":"chat_id","address":"default"}},
    "configFields":{"token":{"label":{"zh":"密钥","en":"Token"},"order":1}},
    "simulation":{"configField":"mode","equals":"simulate"}
  }
}
```

只声明实际支持的能力。字段选项和密钥声明来自 v1 manifest。条件显示使用 showWhen.field 和 showWhen.equals，条件必填由插件 Validate 复验。模板白名单用 ui.templates.configField 指向账号的字符串数组。只读扩展 ui.validateBinding 和 ui.queryReceipt 需要分别实现 sdk.BindingValidator 和 sdk.GenericReceiptQuerier，回执能力须与 delivery_receipts 一致。联网插件在顶层 egressHosts 列出审核过的服务商域名，客户端须支持 HTTPS_PROXY，默认无外网。每个版本只能发布一次，升级须兼容原账号、收件人和内容结构。

```sh
/tmp/notifyctl keygen -key "$HOME/publisher"
/tmp/notifyctl pack -key "$HOME/publisher" -entry entry.json -manifest manifest.json \
  -dir submission linux-arm64=./plugin-arm64 linux-amd64=./plugin-amd64
```

manifest.json 应从已认证的 GET /v1/manifest 保存，摘要忽略头尾空白，禁止重新排版。提交 submission 目录。通过独立渠道核对发布者公钥。

## 市场管理员

先在隔离环境审核实际程序、身份、各架构和外发范围。发布命令由管理员执行，公钥和批准的版本必须取自审核记录。工具验证签名与包摘要，不代替人工授权或运行测试。一个目录只允许一个发布者进程写入。第一次使用空目录可先执行 renew。

```sh
/tmp/notifyctl publish -key "$ROOT_KEY" -dir "$CATALOG" -submission submission \
  -publisher approved-publisher.pub -id vendor.robot@1.0.0
/tmp/notifyctl verify -key "$ROOT_KEY.pub" -dir "$CATALOG"
/tmp/notifyctl renew -key "$ROOT_KEY" -dir "$CATALOG" -days 30
```

CATALOG 为绝对路径。verify 仅下载校验执行机架构匹配的包。发布到门户持久目录时先复制按摘要命名的 ZIP，最后原子替换 catalog.json。保留原目录作为下一次发布输入，禁止重置 revision。至少每 30 天有效期截止前续签一次。离线部署可只读挂载完整目录，将管理服务 TP_CATALOG_URL 指向该绝对路径。

withdraw -id vendor.robot@1.0.0 停止新装，revoke -id vendor.robot@1.0.0 同时禁止恢复并撤销运行路由。两者都要传 -key 和 -dir。发布者密钥泄露时逐版本撤销受影响版本，更新审核记录并重新审核新版本。目录断网时已装版本按已验证快照运行，过期目录不接受新装。备份管理服务状态卷时按密钥级别保护。

## 离线模拟验收

在独立 Docker 测试机执行 `bash cmd/notifyctl/integration.sh`，需要 Go、Bash、Python 3、OpenSSL 和 Docker CLI。脚本会启动拥有 Docker 接口权限的安装服务，无需提供任何服务商密钥。使用 docker:27-cli、alpine:3.21、postgres:16-alpine，首次获取镜像需联网。每个运行中的插件消耗一个独立 Docker 网络，版本切换期间还需要一个临时网络。

脚本先编译 Core 测试程序和管理服务，再生成随机插件 ID、两个版本和临时密钥。先启动空市场，再写入签名包。固定群机器人和手机号模板各自经过安装、进度权限、授权、配置、启用、策略、模拟触发与恢复、重放、升级、回退、撤销授权、卸载和历史保留验证。测试从通知服务的告警事件入口开始，使用本地签名目录和隔离的回环网关。浏览器跳转、生产 TLS、真实设备规则和运营商送达需要单独验收。

超管可用 GET /api/v2/notification-plugin-catalog?progress=1 查询最近一次操作。routed 表示网关可用，平台登记仍可能失败，最终应检查安装响应和本地登记版本。管理服务重启会将未完成的阶段标记为 interrupted。若进程异常退出，排查残留资源时须核对 io.thingspanel.notification.instance 标签和本机状态卷中的 instance-id。

## 正式托管与自动续签

ops/install.sh 供资源中心 Linux 主机使用。运营在主机生成正式密钥，把 KEY_FILE、PUBLIC_KEY_FILE、NOTIFYCTL_SOURCE、CATALOG_SOURCE 设置为文件路径后执行脚本。公钥须与社区镜像及门户内置根一致。私钥值不得写入参数、环境变量、日志或代码仓库。应在受控加密离线介质保存恢复副本，安装脚本拒绝覆盖已有托管密钥。

私钥保存在 /etc/thingspanel-notification/catalog-key，由root所有且权限0600。systemd LoadCredential 在运行时提供给专用无登录用户，每日续签30天目录。资源中心 NOTIFICATION_CATALOG_DIR 设置为 /var/lib/thingspanel-notification/catalog 并只读挂载。该目录独立于dist，门户重发保留发布包。发布和续签使用同一目录串行写入，保留revision。恢复前验证原目录签名及最新revision。

通过 systemctl status thingspanel-notification-renew.timer 和 journalctl -u thingspanel-notification-renew.service 检查运行。监控应覆盖服务failed状态。签名私钥无证书有效期，续签的是目录的有效期。泄露后须更新两端信任根，重新审核受影响版本。提供安装文件不代表生产timer已启用，需要目标机实测确认。
