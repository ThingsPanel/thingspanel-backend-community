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
