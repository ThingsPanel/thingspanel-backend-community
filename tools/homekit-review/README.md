# HomeKit IP 局域网发现工具（评审/现场准备）

本工具是**只读发现**，不是正式接入插件，不需要 Home Assistant。它通过
`_hap._tcp.local.` 的 mDNS 广告找出当前 IPv4 局域网设备候选，不扫描端口、
不连接设备 TCP、不会配对、不接受 PIN、不写入平台。结果始终标记
`verified:false`：广告可能被伪造，不能直接授权。

在实际安装主机、局域网及设备所有者授权下，使用该主机的真实网卡 IP
和子网。示例（测试虚拟地址按现场替换）：

```sh
python3 -m venv .venv
.venv/bin/pip install zeroconf==0.154.1
.venv/bin/python tools/homekit-review/discover.py --interface 192.168.1.10 --subnet 192.168.1.0/24
```

只支持 RFC1918 IPv4、明确选定 /16 至 /30 网段，不使用所有网卡，不向
外部网络发请求。设备需与选定网卡同 LAN/mDNS 可达。重复和冲突结果不
自动采用。若显示未配对，仅表示设备广告状态，必须实际核对设备身份与
所有权、经受信的配对和验证以后才作绑定。子设备 AID 必须在真实配对后
确认；不从 mDNS 猜测，不自动生成/覆盖部署授权文件。无法发现时核对
VLAN、网卡、组播、防火墙，不自动扩大扫描范围。只在受信任的安装机运行。

独立 CI 测试在专用临时网络命名空间用真实 mDNS synthetic fixture 验证，
不会访问用户 LAN。实际家中设备及配对恢复仍待验收。

## 受信任内部传输候选
`transport.py` 是独立一次性 HAP IP 传输组件，由经过身份/权限/目标校验的 Go
后端通过私有继承管道调用，不能作为外部接口或手动配对脚本使用。独立模拟
accessory 不再包含任何控制端实现。此候选只允许首次配对并独立加密验证指定
AID，或受保护读取；未开放任意写入、自动重试、重置、公共路由。实际产品
仍需安全安装信任根、正式生命周期及实物接入验证。

## 受信任安装（仅独立评审）

Linux Ubuntu 24.04、系统 CPython 3.12、AMD64/ARM64。必须由维护人员核对
精确源码提交、依赖来源、许可和安全审查后操作；不在现有生产环境直接执行。
`requirements-runtime.lock` 固定了运行时及全部 21 项传递依赖的版本和
AMD64/ARM64 PyPI 工件哈希，`requirements-build.lock` 固定唯一源码分发
chacha20poly1305 0.0.3 的构建依赖。LGPL 等第三方许可需独立审查；
不把这些依赖源代码或二进制当作自有 Apache-2.0 插件分发。

预先在独立受信评审机下载经哈希核验的对应架构工件，不接受额外软件源、未审核
的 wheel 或运行时在线升级。CI 示例见 workflow。将可信 wheelhouse 置于维护人员
控制的目录，安装需要系统 Python 3.12 的 venv 支持：

```sh
sudo bash tools/homekit-review/install-review-worker.sh /var/lib/thingspanel-hap-review-test /trusted/wheelhouse
```

脚本不覆盖已有路径，离线校验每项依赖；组件和隔离 venv 最终 root 所有，
非 root 后端只读执行。失败留待维护人员检查，不自动删除、不覆盖现有安装。
实际隔离 CI 使用不同的 accessory fixture venv 和已安装的 worker，
验证低权限无法改写 Python 模块，然后通过同一个 Go 适配器完成真实合成协议验收。
安装仍不是正式 ThingsPanel 路由、插件、Docker/Agent 发布或物理验收。
