══════════════════════════════════════════════════════════════
  XEHN — Windows 便携版
  Cloudflare WARP 客户端（AmneziaWG / WireGuard / MASQUE）
══════════════════════════════════════════════════════════════

【使用须知】

  · 本软件开源免费，仅供学习交流使用，禁止售卖。
  · 项目主页：https://github.com/hezhanleiok/xehn
  · 本程序只配置本机隧道，不提供、不代理任何自有服务器。
  · 远程停用功能已移除：不生成控制码、不轮询停用名单，也不会远程阻止连接。
  · 首次连接会为当前设备注册 WARP 账号；便携包不携带账号、设置或运行状态。

【快速开始】

  1. 解压到任意可写目录。
  2. 双击 xehn.exe，打开原生 Windows 窗口。
  3. 选择单层协议或协议组合，再点击首页“连接”。
  4. 系统代理模式可直接使用；TUN 需要右键“以管理员身份运行”。

【可变上游资源】

  · 首次启动会在程序目录生成 runtime-resources.json，保存 VPN Gate
    API/pool、IP 分类、数据面探测、吞吐测速的可修改上游地址，以及
    WARP 主/扩展扫描端口和 MASQUE 端口表。
  · 缺失或单字段错误会自动回落内嵌默认并原子修复；整份 JSON 损坏会
    先保留 runtime-resources.corrupt-*.bak。合法但暂时不可达的地址不会
    被改回默认；修改在下次启动生效，GUI、CLI 和后台 guard 使用同一快照。
  · 该文件只开放上游资源，不开放 TLS 校验、协议加密、DNS 守护、路由、
    防火墙或进程清理等安全不变量。
  · 启动时若修复了损坏/非法资源字段，或采用了合法自定义值，首次打开
    日志页会在最新行显示橙色告警：“请勿随意变更文件，会影响软件性能和使用。”
    同一启动轮只提示一次；首次正常生成或稳定默认文件不告警。
  · GUI 运行期间每约2秒检查文件内容与新增损坏备份；运行中删除、破坏
    或改写也会修复并即时告警。运行中不热更新参数，新值下次启动生效。
  · tunables.warp 可调整 WARP/MASQUE 连接尝试、速度门槛、确认下载、
    MASQUE 冷启动探针和 TUN 就绪等待；字段带 bps/bytes/seconds/ms 单位。
  · tunables.vpngate 可调整 VPN Gate 缓存/失败记忆 TTL、节点与解析上限、
    候选数、订阅前站、拉取/分类超时、探测并发与 race grace；字段带单位。
  · sources 还可调整 OpenVPN、订阅延迟、核心延迟、DNS 与 IPv6 出口探测
    地址；network.ipv6_scan_seed 可调整 IPv6 可达性扫描种子。明文 HTTP
    仅允许明确兼容的 gstatic 探测项，IPv6 trace 必须是 IPv6 字面量。
  · WARP/MASQUE 注册仅允许 api.cloudflareclient.com 的版本化 /v0aXXXX/reg
    路径，注册请求拒绝重定向；MASQUE CONNECT URI 只允许官方地址。Geo
    镜像只能启停和重排代码批准的五个来源；应用/核心更新源仍固定在代码中。
  · sources.dns_resolvers 可调整国内解析器IP、国内DoH、bootstrap、境外
    IPv4/IPv6 DoH和DNS服务域名；只接受公网单播地址，境外必须HTTPS且
    地址族匹配。198.18.0.0/15、ULA与本地1053端口等内部资源不在此文件。
  · tunables.openvpn 可调整实际建立出口时的组合尝试上限、出站握手超时、
    完整/已证明路径窗口、验证下载字节数与超时、最低可用 Bps 和速度重试；
    完整窗口与单次预热上限由握手超时自动派生，短窗口必须小于完整窗口。
  · tunables.psiphon 可调整 underlay 数据面、侧车本地 SOCKS 与真实隧道
    等待上限，以及出口测速字节数、超时、最低 Bps 和偏慢重启次数；健康
    守护的连续重启上限仍由受控代码管理。
  · tunables.health 可调整健康守护检查间隔、连续失败阈值、单源探测超时
    与整轮预算；整轮预算不得小于单源窗口。MASQUE 冷启动窗口仍归 warp 组，
    健康所有权、修复顺序和用户断开优先等逻辑不开放。
  · tunables.ranking 可调整速度排序的普通端点探测数、MASQUE 探测数、
    吞吐档位倍率和稳态采样的分段宽度；MASQUE 探测数不得小于普通端点。
  · tunables.subscription 可调整订阅单次/总超时、最大尝试次数、重试间隔
    与延迟测试上限；总超时不得小于单次超时，SSRF 与响应体上限不开放。
  · tunables.openvpn_probe 可调整 OpenVPN 握手/下载采样、字节预算、
    节点超时、手动/UDP自动并发和临时探针端口；仍保持进程内批次串行。

【当前支持的组合】

  · 单层直接连接：WireGuard、AWG、MASQUE H3、MASQUE H2
  · 单层 + Psiphon：WG/AWG/MASQUE H3/MASQUE H2 + Psiphon
  · 单层 + OpenVPN：WG/AWG/MASQUE H3/MASQUE H2 + VPN Gate OpenVPN
  · GOOL / WARP-in-WARP：WG/AWG 外层与 WG/AWG 内层的 4 种配对
  · MASQUE in MASQUE：固定两层 MASQUE

  链式组合不支持再叠 Psiphon/OpenVPN。MASQUE H2、MASQUE in MASQUE
  依赖可用端点资源；扫描不到资源时不会继续伪装连接成功。

【图形界面】

  · 首页：连接按钮、计时、协议选择、流量/延迟和运行提示。
  · 模式：WARP/订阅模式、内外层协议、订阅和节点管理。
  · 设置：系统代理/TUN、本地端口、局域网共享、IPv6、路由预设、
    Psiphon/OpenVPN 出口与地区、DNS 守护状态、开机启动/自动连接。
  · 日志：运行日志、连接阶段记录和诊断复制。
  · 关于：程序/核心版本、更新和项目链接。

  主题支持浅色/深色/跟随系统；语言支持中文/English。

【固定策略】

  · REST 控制器默认固定 9090（与混合端口冲突时取相邻端口）；混合端口可修改。
  · MTU 自动选择；端点超时固定 2 秒；启动时默认不强制重扫。
  · 自动健康修复、自定义 DNS 关闭、DNS 关闭开关和 DNS 防泄漏关闭
    不由设置页开放；手改 settings.json 也不能解除。
  · settings.json 带 schema_version，保存采用原子替换；损坏时备份为
    settings.corrupt-*.bak 并记录日志。

【Psiphon 出口】

  · core\psiphon.exe 与 core\client.config 必须成对存在。
  · Psiphon 是独立进程，经本机 SOCKS 成为最终出口。
  · 当前上游官方 Windows 二进制未签名。正式工作流从固定 v2.0.44 源码
    在独立模块构建 amd64 sidecar；若发布方提供受信任证书，打包脚本会同时签名
    主程序与 sidecar。未提供证书时仍为 NotSigned，智能应用控制/WDAC
    可能拦截未签名映像。
  · 启动时只读预检程序文件、官方配置、PE 证书表和 Windows
    策略状态，不创建或终止进程；失败原因显示在设置页。
  · 测试目录中的 core\psiphon-xehn.exe 优先于原装 core\psiphon.exe。

【VPN Gate / OpenVPN】

  · VPN Gate 由志愿者提供公共节点，不提供商业 VPN 的隐私或质量承诺。
  · 首页使用 VPN Gate 时会显示橙色公共中继隐私提示。
  · 默认只显示、测速和使用 TCP 中继。
  · 现场已确认 WireGuard/AWG/MASQUE H3 可经 UDP OpenVPN 中继出网。
    节点选择器提供正式的“UDP模式:关/开”，默认关闭；打开时剔除 TCP，
    把 UDP 节点写入专用文件 vpngate-udp-nodes.json，刷新、测速、连接和
    修复都只使用该 UDP 池。固定 UDP 节点只作为首选，失败后自动轮换
    其他 UDP 节点。CLI 对应 --openvpn-udp-only，旧 --openvpn-allow-udp
    为同义别名。MASQUE H2 尚无成功样本，公共 UDP 节点仍可能单独超时。
  · “节点排序”与 UDP 池联动：UDP 模式开启且速度优先开启时，首次建立
    或刷新 UDP 池会先做真实 OpenVPN 握手/下载测速，再把排序结果写入
    vpngate-udp-nodes.json；关闭节点排序时直接保存上游快照而不自动测速。
    自动排序刷新未完成时提示等待后再连接，避免重复测速或旧快照覆盖
    新结果；正在连接或切换期间也不启动 VPN Gate 刷新。
    超时只标“未确认”，资源不删除，也不写入连接失败记忆。测速采用 HTTP
    入站、UDP OpenVPN 出站，证明隧道有效，不等同于原生 SOCKS5 UDP 测试。
  · 当前不支持导入自有 .ovpn。

【TUN 与 DNS 守护】

  · 仅管理员 TUN 会话需要。
  · 只守护持有默认路由的 Ethernet/PPP/Wi-Fi/WWAN 上行，不改 Hyper-V、
    Docker、WSL、其它 VPN 或 XEHN 自身虚拟网卡。
  · IPv4 守护地址只有 198.18.0.2；IPv6 只有 fdfe:dcba:9876::2。
  · 写入前原子保存 dns-guard.json；写入失败会回滚，回滚不完整时保留
    基线并在设置页显示“DNS守护有残留”。
  · 断开、失败清理、giveUp、启动自愈和退出都会尝试恢复宿主 DNS。

【目录说明】

  xehn.exe              唯一的程序文件，GUI/CLI 共用
  core\mihomo.exe       流量核心，可独立升级
  core\psiphon.exe      Psiphon sidecar；client.config 为官方配置
  core\psiphon-xehn.exe 可选的自建测试 sidecar（若存在则优先）
  core\geosite.dat      绕过大陆分流所需 Geo 数据
  core\geoip.metadb     绕过大陆分流所需 Geo 数据
  licenses\GPL-3.0.txt  GPL-3.0 许可证
  THIRD_PARTY_NOTICES.md 第三方组件和再分发说明

  运行时生成：warpscout-account.json、settings.json、state.json、
  cache.json、core\config.yaml、xehn.log、dns-guard.json 等。
  不要把本机 warpscout-account.json 复制到另一台设备。

【命令行示例】

  xehn.exe gui
  xehn.exe register
  xehn.exe connect -p awg
  xehn.exe connect -p awg --psiphon
  xehn.exe connect -p awg --openvpn
  xehn.exe connect -p wwarp -outer-proto awg -inner-proto wg
  xehn.exe connect -p masque-mm
  xehn.exe status
  xehn.exe disconnect

  旧的 gui --web 浏览器模式不在当前构建中。

【常见问题】

  Q：连接后没有网络？
  A：查看日志页和 xehn.log；无互联网、无端点资源、DNS 守护失败会分别给出
     提示。先断开再重连，或在系统代理/TUN 之间切换排查。

  Q：为什么页面没有自动修复/重扫/MTU/DNS 开关？
  A：这些策略已在当前构建中内部固定，避免与健康守护和 DNS 防泄漏冲突。

  Q：为什么 UDP 节点默认看不到？
  A：UDP over OpenVPN 已现场实测可用，但正式“UDP模式”默认关闭，只使用
     TCP；需要时在节点选择器显式打开。该模式使用独立 UDP 节点池，打开时剔除
     TCP，刷新和连接都只保留 UDP；固定节点失败会自动轮换其他 UDP。具体公共
     节点仍可能下线、端口受限或握手超时。

  Q：为什么 +Psiphon 开关被禁用？
  A：见设置页副标题。可能是缺少 core\psiphon.exe/client.config，或 Windows
     智能应用控制/WDAC 阻止了未签名映像。项目本身不绕过系统代码完整性策略。

──────────────────────────────────────────────────────────────
  基于 vernette/warpscout 的扫描引擎思路 + 独立 mihomo 核心
  可选 Psiphon 独立 sidecar 与 VPN Gate OpenVPN 出口
──────────────────────────────────────────────────────────────
