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

运行时在程序目录生成 `warpscout-account.json`、`settings.json`、`state.json`、`runtime-resources.json`、`cache.json`、`xehn.log` 和 `core\config.yaml` 等文件。不要把本机账号文件复制给另一台设备。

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

`runtime-resources.json` 保存可变上游资源，首次启动时由内嵌可信默认值生成，GUI、CLI 和后台 guard 共用一次初始化得到的只读快照。当前 schema v1 覆盖 VPN Gate 直连 API、pool 镜像、ip-api/ipwho 分类地址、数据面与吞吐探测源、OpenVPN/订阅/核心延迟/DoH/IPv6 出口探测地址，以及 WARP/MASQUE 端口表与 IPv6 扫描种子。GUI 空闲位置探测复用 `data_plane_urls` 和 ipwho 分类源，不再单独硬编码地址。文件缺失或单字段非法时只修复对应字段并原子写回；整份损坏时先备份为 `runtime-resources.corrupt-*.bak`；合法但暂时不可达的 URL 不会被重写。资源文件可修改并保留合法自定义项，但不能关闭 TLS 校验、协议安全约束、DNS 守护、路由或防火墙规则；修改在下次启动生效。

`sources.warp_registration_url` 与 `sources.masque_registration_url` 仅允许官方 `api.cloudflareclient.com` 下的 `/v0aXXXX/reg` 版本路径；注册请求禁止任何重定向，避免公钥或设备令牌被转发。`sources.masque_connect_uri` 只允许官方 `https://cloudflareaccess.com`。`sources.geo_data_source_order` 只能启停、重排代码批准的五个 Geo 镜像，不能注入新主机。应用自更新、mihomo 核心更新源和第三方注册 relay 仍固定在受控代码中，待发布方签名/固定摘要校验落地前不开放任意 URL。

`sources.dns_resolvers` 单独保存公共 DNS 服务：国内解析器 IP、国内 DoH URL、仅用于解析 DoH 域名的国内明文 bootstrap、境外 IPv4/IPv6 DoH URL 和国内 DNS 服务域名。IPv4/IPv6 URL 要求对应地址族公网 IP 字面量，所有地址拒绝私网、回环、链路本地、组播、文档保留和 `198.18.0.0/15`；境外不开放明文 DNS。mihomo DNS、DoH 阻断规则和订阅延迟规则共享同一快照。TUN/DNS 守护内部地址、ULA、端口与回滚算法不属于该组。

如果启动初始化实际修复了损坏/非法字段，或资源值被合法自定义为不同于默认值，首次进入“日志”页时会在最新可见行追加一条橙色 WARN：“请勿随意变更文件，会影响软件性能和使用。”同一启动轮只追加一次。首次正常生成默认文件或稳定默认文件不会显示该告警。

GUI 运行期间每约 2 秒只读比较资源文件内容和新增损坏备份。运行中删除、破坏或合法改写文件时，主实例会即时调用同一修复器并把橙色 WARN 追加到当前日志末尾；其他实例创建的新 `.corrupt-*.bak` 也会被主实例发现。为避免连接中途改变协议，运行中的内存参数快照不会热更新，合法新值在下次启动生效。

`tunables.warp` 已开放 WARP/MASQUE 连接尝试上限、提前停止数、验证重试间隔、最低下行 Bps、速度重试次数、确认下载字节数/超时、MASQUE 冷启动单源超时/总预算，以及 TUN 适配器就绪等待/轮询间隔。字段名直接标明 `bps`、`bytes`、`seconds`、`ms` 单位；超范围字段回落默认，MASQUE 预算小于单源超时或 TUN 轮询不小于等待时间时成对回落默认。

`tunables.vpngate` 已开放缓存/失败记忆/最近成功/速度记忆 TTL、最大节点数、解析上限、单次连接候选数、订阅前站数、直连/代理/分类超时、TCP 探测并发与超时、race grace、云端 pool 超时与最大年龄。`parse_cap` 必须不小于 `max_nodes`、`connect_nodes` 不得大于 `max_nodes`，约束矛盾时三项成组回落默认；单位均写入字段名。

`tunables.openvpn_probe` 已开放握手等待、TCP 预检超时、最小下载样本、下载窗口、采样预热/分段、单节点字节、总字节、总上限、单节点超时、手动并发、UDP 自动排序并发和临时 mixed/API 端口。采样、流量、超时、并发、端口跨字段矛盾按相关字段组回落默认；运行中的探针批次串行约束仍由代码保证。

`tunables.openvpn` 是实际建立 OpenVPN 出口的主连接组，可调整基础端点与中继组合尝试上限、mihomo 出站握手超时、完整窗口宽限、已证明路径后的短握手窗口、验证下载字节数与超时、最低可用 Bps 和速度重试次数。完整预热窗口由 `handshake_timeout_seconds + warmup_grace_seconds` 计算，控制器单次预热上限等于出站握手超时；`proven_warmup_window_seconds` 必须严格小于完整窗口，矛盾时这三个相关字段成组回落默认。它与只负责测速的 `openvpn_probe` 组相互独立。

`tunables.psiphon` 是实际建立 Psiphon 出口时的连接预算，可调整等待底座 underlay 数据面、等待侧车本地 SOCKS 监听、等待真实隧道通知、最终出口测速字节数与超时、最低可用 Bps 和因偏慢重启服务器的次数。连接路径与健康修复共用同一组超时；慢但可用的 Psiphon 出口不会被误判失败，健康守护连续重启上限仍保留在受控代码中。

`tunables.health` 控制独立健康守护每轮探活间隔、连续失败后触发修复的阈值、单数据源探测超时和整轮探测总预算。默认每10秒检查、连续3次失败才修复、单源5秒、整轮17秒；若整轮预算小于单源超时，两者成对回落默认。后两项同时用于首次连接的稳态数据面探测；MASQUE 冷启动的专用更宽窗口仍由 `tunables.warp` 管理。健康所有权、修复顺序、连续失败清零和用户断开优先等安全逻辑不开放。

`tunables.ranking` 控制启用“速度优先”排序时最多实测多少个延迟靠前的候选：普通端点默认4个、MASQUE 默认8个，并开放不同吞吐档位的最小倍率（默认1.5倍）与稳态采样的分段宽度（默认500ms）。MASQUE 探测数不得小于普通端点，否则两者成对回落默认；倍率必须大于1且不超过10，分段范围为50～2000ms。排序模式、并行流数、预热/稳态窗口、中位值算法和核心能力探测仍由受控代码管理。

`tunables.subscription` 开放订阅拉取单次超时（默认20秒）、父级总超时（默认50秒）、最大尝试次数（默认3）、重试间隔（默认700ms）和订阅节点延迟测试上限（默认5000ms）。总超时不得小于单次超时；响应体上限、SSRF/主机校验、重定向限制和节点字段白名单仍保留在代码。探测地址字段只允许 HTTPS，OpenVPN/核心延迟的明文 gstatic 兼容目标必须显式指向 `www.gstatic.com`；IPv6 trace 必须使用无 zone 的 IPv6 字面量。

## Psiphon 出口

- `core\psiphon.exe` 与官方 `core\client.config`（或 `PSIPHON_CONFIG`）成对需要；缺失时 `+Psiphon` 不可用。
- Psiphon 独立进程运行，经本机 SOCKS 成为最终出口；主程序不并入其 GPL 代码。
- 官方二进制仓库当前 Windows 文件为未签名 i686。项目工作流使用 `build-psiphon-sidecar.ps1` 固定上游 `v2.0.44` 源码提交，在独立 Go 模块中构建 amd64 sidecar，从而隔离主程序的 `qpack v0.6.0` 与 Psiphon 的 `qpack v0.4.0`。
- 本地测试可把自建 sidecar 放为 `core\psiphon-xehn.exe`，程序会优先使用它且不覆盖原装 `psiphon.exe`。
- 启动时会只读检查文件、官方配置、PE 证书表和 Windows 智能应用控制状态；不创建、挂起或终止任何进程。真正启动时仍由 Windows 校验签名链和企业 WDAC 策略。
- 自建 sidecar 与 `xehn.exe` 默认仍为 `NotSigned`。`pack.ps1` 可以通过 PFX 和 signtool 同时签名主程序与待打包的 Psiphon sidecar；未提供受信任证书时不伪造签名。Smart App Control/WDAC 可能阻止未签名程序，预检只能提前说明原因，不能绕过系统策略。

## VPN Gate / OpenVPN 出口

- VPN Gate 节点由志愿者提供，质量和隐私承诺有限，可能出现下线、拥塞、滥用或流量元数据暴露。首页橙色提示仅说明这一事实。
- 选择器默认只显示并自动选择 TCP 中继。
- 2026-12-29 现场使用 mihomo v1.19.36 实测：OpenVPN 出站以 `proto: udp` 拨到固定 VPN Gate UDP 节点，并经由 `dialer-proxy` 指向的 WARP 底座承载；WireGuard+OpenVPN、AWG+OpenVPN、MASQUE H3+OpenVPN 均有 HTTPS/吞吐/DNS 数据面成功记录。日志中的 `[TCP]` 是 mihomo 收到的本机应用连接类型，不是 OpenVPN 到 VPN Gate 的承载协议。MASQUE H2+OpenVPN 尚无成功样本，公共节点仍可能因端口或握手超时单个失败。
- 节点选择器提供正式的 `UDP模式:关/开`，默认关闭。关闭时只使用 TCP 中继；打开时会从当前已扫描列表剔除 TCP，把 UDP 节点写入独立的 `vpngate-udp-nodes.json`，之后的刷新、连接、健康修复和手动测速都只使用这个仅 UDP 专用池，不再与 TCP 混用。模式切换会清除旧的跨协议固定节点。
- UDP 模式下点击固定节点表示“优先使用”：程序先尝试该节点，若它在当前尝试预算内无法成功，会继续自动轮换专用池中的其他 UDP 节点，以提高连通性。固定设置保留，便于下次仍优先尝试。CLI 使用 `--openvpn-udp-only`，旧 `--openvpn-allow-udp` 保留为同义别名，两者默认关闭。
- 设置页“节点排序”与 UDP 专用池联动：UDP 模式开启且节点排序为“速度优先”时，首次建立或刷新得到的 UDP 池会先经受控的真实 OpenVPN 握手与下载测速，再按实测速率排序写入 `vpngate-udp-nodes.json`；关闭节点排序时，刷新所得 UDP 资源直接写入专用缓存，不启动自动测速。自动排序只把已测速或仅握手可用的节点排在前面，超时节点记为“未确认”并保留资源，不删除、不写入连接失败记忆。测速使用 HTTP 入站承载于 UDP OpenVPN 出站，证明 UDP 握手和隧道数据面有效，不等同于原生 SOCKS5 UDP 载荷测试。
- 自动排序刷新进行期间，首页连接、协议切换重连和分流重连会等待本轮完成，避免连接读取旧的较小快照后重复测速并回写旧结果；正在连接或切换期间也拒绝再启动 VPN Gate 刷新，形成双向互斥。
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
  -Version "v2.0.0-local-test" `
  -MihomoPath "core\mihomo.exe" `
  -PsiphonExePath "core\psiphon.exe" `
  -PsiphonConfigPath "core\client.config"

# 仅验证 Psiphon 独立源码构建
powershell -ExecutionPolicy Bypass -File .\build-psiphon-sidecar.ps1
```

`pack.ps1` 生成 windowsgui 子系统程序，使用固定版本的 `goversioninfo` 嵌入清单、图标与正式 Windows 版本资源，保留默认符号信息，校验核心与 Geo 数据，排除账号和运行状态，再生成 `dist/XEHN.<version>.zip`。可用 `-BuildStamp yyyyMMdd-HHmm` 固定此时间戳，使同一次源码重建得到相同的 `xehn.exe` 哈希。Psiphon 工作流固定在独立模块构建，不使用主仓库 `go.mod` 中的 QUIC/QPACK 版本。

## 命令行示例

双击与带子命令使用同一个 `xehn.exe`：

```powershell
xehn.exe gui
xehn.exe register
xehn.exe connect -p awg
xehn.exe connect -p masque --tun
xehn.exe connect -p awg --psiphon
xehn.exe connect -p awg --openvpn
xehn.exe connect -p awg --openvpn --openvpn-udp-only   # 正式仅 UDP 模式，默认关闭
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
