# CE126 社区版安装镜像

正式发布时，thingspanel-go 使用 community-api 的 Encore standalone，继续监听 9999，入口仍为 /go/src/app/ThingsPanel-Go。独立的 thingspanel-encore 继续提供原生服务。普通 docker build 与跨平台压缩包仍编译根模块。

在带 .git 目录的标准检出中，使用 Encore 1.58.6、Go 和 Docker 复验。将 VERSION 设置为待验版本，在仓库外生成产物。

```bash
out=$(mktemp -d)
bash deploy/release/build-community.sh "$VERSION" "$out"
docker buildx build --target community --build-context "community-binaries=$out" \
  --build-arg VERSION="$VERSION" --platform linux/amd64,linux/arm64 .
```

本地分别构建了两个架构，核对了 366 个操作、250 条路径、程序依赖、镜像内程序与配置、版本、通知工具和监听地址设置。断网注入缺失的业务配置，两个架构都到达 community 初始化并报告预期错误。该错误下进程可能返回 0，验收应检查 /health 及业务接口。

未发布、未执行安装升级、未联通数据库和 MQTT。安装验收时须去掉覆盖 ThingsPanel-Go 的实验挂载。自定义业务配置请使用 TP_COMMUNITY_CONFIG_FILE。
