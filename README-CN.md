# XEHN

XEHN 是面向 Windows 的 Cloudflare WARP 客户端：复用 `vernette/warpscout` 的端点扫描思路，由外置 `mihomo` 承载实际流量，并可在单层 WARP 底座上叠加 Psiphon 或 VPN Gate OpenVPN 出口。本文只描述当前源码和候选构建实际具备的能力与限制。

## 连接模式

XEHN 把“底座协议”和“最终出口”分开。当前可组合出 17 种模式：

| 类别 | 模式 | 说明 |
|---|---|---|
| 单层直出（4） | WireGuard、AWG、MASQUE H3、MASQUE H2 | 最终出口为 WARP；MASQUE H2 依赖可用资源 |
| 单层 + Psiphon（4） | WG/AWG/MASQUE H3/MASQUE H2 + Psiphon | Psiphon 是独立 sidecar，经本机 SOCKS 充当最终出口 |
| 单层 + OpenVPN（4） | WG/AWG/MASQUE H3/MASQUE H2 + VPN Gate | 由 mihomo 原生 OpenVPN 出站连接公共 VPN Gate 节点 |
| GOOL / WARP-in-WARP（4） | WG 外层+WG 内层、WG+AWG、AWG+WG、AWG+AWG | 两层 WARP 由 `dialer-proxy` 串联 |
| MASQUE in MASQUE（1） | MASQUE 外层 + MASQUE 内层 | 固定两层 MASQUE，依赖可用资源 |

约束：链式模式不能再叠 Psiphon/OpenVPN；OpenVPN 与 Psiphon 互斥；这些出口和嵌套模式均按 IPv4 设计。MASQUE H2、MASQUE in MASQUE 在扫描不到端点资源时无法建立连接。

## 便携运行

1. 解压正式或候选便携包到任意可写目录。
2. 双击 `xehn.exe` 打开原生 Windows 窗口，无控制台黑窗。
3. 首次连接会为当前设备注册 WARP 账号并扫描端点。ZIP 不包含账号、state、settings 或缓存。

目录结构：

```text
XEHN\
├── xehn.exe
├── core\
│   ├── mihomo.exe        Windows amd64 / GPL-3.0
│   ├── psiphon.exe       Psiphon ConsoleClient / GPL-3.0
│   ├── client.config     Psiphon 官方配置，+Psiphon 必需
│   ├── server_list.dat   Psiphon 初始服务器列表
│   ├── geosite.dat       绕过大陆分流需要
│   └── geoip.metadb      绕过大陆分流需要
├── licenses\GPL-3.0.txt
├── THIRD_PARTY_NOTICES.md
└── README.txt
```

运行时在程序目录生成 `warpscout-account.json`、`settings.json`、`state.json`、`cache.json`、`xehn.log` 和 `core\config.yaml` 等文件。不要把本机账号文件复制给另一台设备。

## 图形界面

左侧导航为：**首页、模式、设置、关于、日志**。

- 首页：连接按钮、连接/尝试计时、协议组合选择、出口与分流提示、流量和延迟。连接中按钮保持静态，只有计时数字更新；无互联网、无端点资源时在计时位置给出明确提示。使用 VPN Gate 时，计时两侧显示橙色提示 `出口资源含自愿者提供端点连接` 与 `请注意个人隐私的保护。`
- 模式页：WARP 模式与订阅模式、协议芯片、外层/内层选择、订阅和节点管理。
- 设置页：连接方式（系统代理/TUN）、本地混合端口、局域网共享与认证、IPv6、DNS 守护状态、路由预设/域名规则、Psiphon/OpenVPN 出口和地区、开机启动/启动后自动连接。
- 日志页：运行日志、连接阶段记录和诊断信息复制。
- 关于页：版本、核心版本、客户端更新、核心更新和项目链接；不再提供远程停用卡片。

主题支持浅色、深色、跟随系统；语言支持中文和 English。

## 固定策略与可观察状态

以下项目由程序内部固定，不再由设置页或手改 `settings.json` 开放：

- REST 控制器默认固定 `127.0.0.1:9090`（若与用户配置的混合端口相同则自动取相邻端口）；混合端口可在设置页配置。
- MTU 使用自动策略；单次端点超时固定为 2 秒；每次启动重新扫描默认关闭。
- 自动健康检查/修复启用；自定义 DNS、关闭 DNS 和关闭 DNS 防泄漏均不可通过设置文件解除。
- DNS 泄漏保护默认且固定开启。TUN 下只对持有默认路由的物理/移动上行做 DNS 守护，设置页显示 `DNS守护已生效`、`DNS守护未生效` 或 `DNS守护有残留`。

`settings.json` 带 `schema_version`，保存采用临时文件 + `Sync` + 原子替换。读取旧结构会记录迁移日志；损坏文件会先备份为 `settings.corrupt-*.bak` 再回退默认值。

## Psiphon 出口

- `core\psiphon.exe` 与官方 `core\client.config`（或 `PSIPHON_CONFIG`）成对需要；缺失时 `+Psiphon` 不可用。
- Psiphon 独立进程运行，经本机 SOCKS 成为最终出口；主程序不并入其 GPL 代码。
- 官方二进制仓库当前 Windows 文件为未签名 i686。项目工作流使用 `build-psiphon-sidecar.ps1` 固定上游 `v2.0.44` 源码提交，在独立 Go 模块中构建 amd64 sidecar，从而隔离主程序的 `qpack v0.6.0` 与 Psiphon 的 `qpack v0.4.0`。
- 本地测试可把自建 sidecar 放为 `core\psiphon-xehn.exe`，程序会优先使用它且不覆盖原装 `psiphon.exe`。
- 启动时会检查文件、官方配置及 Windows 代码完整性策略；策略探针只创建挂起进程并立即终止，不执行 Psiphon 代码。
- 自建 sidecar 与 `xehn.exe` 默认仍为 `NotSigned`。Smart App Control/WDAC 可能阻止未签名程序；项目没有受信任发布证书，预检只能提前说明原因，不能绕过系统策略。

## VPN Gate / OpenVPN 出口

- VPN Gate 节点由志愿者提供，质量和隐私承诺有限，可能出现下线、拥塞、滥用或流量元数据暴露。首页橙色提示仅说明这一事实。
- 选择器默认只显示并自动选择 TCP 中继。
- mihomo v1.19.35 的上游 OpenVPN 出站与 `dialer-proxy` 已存在 UDP 路径，配置也能被真实核心 `-t` 接受；但本项目历史上在真实网络测得 UDP 中继握手超时，新版本尚未完成现场验收。因此 UDP 标记为 `UDP实验`，默认关闭。
- 在节点选择器点击 `UDP实验:关/开` 后，才显示、测速并允许固定 UDP 中继；自动排序仍把 UDP 放在 TCP 后面。关闭实验会清除 UDP 固定节点。CLI 对应 `--openvpn-allow-udp`，默认关闭。
- 当前尚未提供导入自有/可信 `.ovpn` 的入口。

## TUN 与 DNS 守护

- TUN 需要管理员权限；WinTUN 由 mihomo 核心提供。
- 守护只修改有默认路由的 Ethernet、PPP、Wi-Fi、WWAN 上行，排除 Hyper-V、Docker、WSL、其它 VPN 与 XEHN 自身。
- IPv4 只写入 `198.18.0.2`，IPv6 只写入 `fdfe:dcba:9876::2`，两者都是只能经 WinTUN 到达的对端地址。
- 修改前原子保存 `dns-guard.json`；任一字段写入失败会逆序回滚本次尝试字段。回滚完整则删除快照，回滚失败则保留原始基线并显示“DNS守护有残留”。
- 断开、失败清理、giveUp、启动自愈和退出路径都会尝试恢复。已连接 TUN 时最多每 30 秒做一次只读残留检查，发现 RA/RDNSS 重新注入的 IPv6 解析器后保持降级告警。
- 真实的多网卡、DHCP/静态、断电和 RA 重注入场景仍应在独立环境回归；本轮代码验证没有修改测试机的真实 DNS。

## 远程停用功能已移除

上游旧版本包含远程停用客户端的功能，本项目已主动移除：程序不生成控制码、不下载停用名单、不轮询远程状态，也不会因控制名单禁止连接。`control.go` 只保留兼容桩，返回 `DISABLED` 和 `Stopped=false`；旧 `settings.json` 中残留的 `control_code` 不产生远程控制效果。

## 更新

- 关于页可检查客户端 GitHub Release，并下载匹配的便携包；替换前校验程序文件，失败时保留当前版本。
- 核心页面可检查/升级 `mihomo.exe`；也可退出程序后手工替换 `core\mihomo.exe`。
- 替换核心后程序会重新探测它实际支持的协议。解析配置成功不等于某个节点或上游网络一定可达。

## 构建与打包

主模块要求 Go 1.26.3（项目脚本也支持仓库内 `.gomod` 工具链）。正式入口是根目录 `pack.ps1`，GitHub 的 `.github/workflows/build-win.yml` 同样调用它；手工 `go build` 只用于诊断，不应当冒充正式便携包。

```powershell
# 构建 mihomo + 自建 Psiphon sidecar 的便携 ZIP
powershell -ExecutionPolicy Bypass -File .\pack.ps1 `
  -Version "v1.1.66-local-test" `
  -MihomoPath "core\mihomo.exe" `
  -PsiphonExePath "core\psiphon.exe" `
  -PsiphonConfigPath "core\client.config"

# 仅验证 Psiphon 独立源码构建
powershell -ExecutionPolicy Bypass -File .\build-psiphon-sidecar.ps1
```

`pack.ps1` 生成 windowsgui 子系统程序，嵌入清单/图标，校验核心与 Geo 数据，排除账号和运行状态，再生成 `dist/XEHN.<version>.zip`。Psiphon 工作流固定在独立模块构建，不使用主仓库 `go.mod` 中的 QUIC/QPACK 版本。

## 命令行示例

双击与带子命令使用同一个 `xehn.exe`：

```powershell
xehn.exe gui
xehn.exe register
xehn.exe connect -p awg
xehn.exe connect -p masque --tun
xehn.exe connect -p awg --psiphon
xehn.exe connect -p awg --openvpn
xehn.exe connect -p awg --openvpn --openvpn-allow-udp   # UDP 实验，默认关闭
xehn.exe connect -p wwarp -outer-proto awg -inner-proto wg
xehn.exe connect -p masque-mm
xehn.exe list -p wwarp -outer-proto awg -inner-proto wg
xehn.exe status
xehn.exe disconnect
```

旧的 `gui --web` 浏览器界面不在此构建中。`list` 对嵌套协议需要同时给出外层和内层协议才能列出对应缓存组合。

## 测试说明

- 当前环境使用仓库内 Go 1.26.3，并建议先加载 `.gomod\go-env.ps1`。
- 分析修复使用定向测试覆盖扫描缓存、Psiphon 预检、OpenVPN UDP 策略、DNS 守护事务、设置迁移等纯逻辑；真实核心配置测试可设置 `WARP_TEST_MIHOMO` 后运行 `go test -run TestOpenVPNRender .` 等。
- **已知基线限制：完整 `go test ./...` 当前不会全绿。** 仓库主动移除了远程停用符号，但遗留 `control_test.go` 仍引用旧符号，导致该测试包编译失败；本地修复使用 `.gomod/testoverlay/overlay.json` 屏蔽该遗留测试文件后执行定向测试。不要为让旧测试通过而恢复远程停用功能。
- 部分测试会访问外部 URL 或真实核心；不应在承载日常网络的 TUN 会话上无条件运行会启动核心、改路由/DNS/代理或占用默认端口的测试。

## 第三方组件与许可

- `mihomo`：单独进程、GPL-3.0，具体版本与来源见运行日志和 `THIRD_PARTY_NOTICES.md`。
- `psiphon-tunnel-core`：单独进程、GPL-3.0；固定源码 `v2.0.44` 提交 `97c7eb11de4e7f5ebb3cfe7ee4c823764ca6aa21`。
- 再分发便携包时需保留 GPL 许可证文本、对应源码获取方式及第三方组件说明；运行外部核心的行为边界以该说明为准。

项目不提供任何自建服务器资源。WARP、Psiphon、VPN Gate 的可用性、速度、隐私属性与地区结果由各自上游和当前网络决定，软件不对这些外部服务作保证。
