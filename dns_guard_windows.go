package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/xhwarp/warp-client/internal/core"
)

// dnsGuardPath is where the pre-connect resolver configuration is parked while a
// TUN session is up.
//
// The file is the repair record, not a cache: if the client is killed mid-session
// the adapters are still pointed at our guard resolvers, and the next start has
// to put them back without asking the user to remember what they were.
func dnsGuardPath() string {
	d, err := appDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "dns-guard.json")
}

type dnsGuardFailure struct {
	err      error
	residual bool
}

func (e *dnsGuardFailure) Error() string {
	if e.residual {
		return e.err.Error() + "（宿主机仍有 DNS 守护残留，请保持管理员权限并断开连接或重启客户端完成恢复）"
	}
	return e.err.Error()
}

func (e *dnsGuardFailure) Unwrap() error { return e.err }

func dnsGuardSnapshotExists() bool {
	path := dnsGuardPath()
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

// guardHostDNS 把宿主机活动网卡的解析器指向只能经隧道到达的地址，并在失败时
// 立即回滚。返回 error 表示 DNS 守护未完全生效，调用方据此把宿主机接管标为降级。
//
// 如果不改系统网卡，Windows 会同时询问隧道解析器和路由器下发的 ISP 解析器；
// 局域网解析器通常更快返回，导致应用看似在用隧道、DNS 查询却从本地泄漏。
func guardHostDNS(tunName string) error {
	path := dnsGuardPath()
	if path == "" {
		return fmt.Errorf("无法定位 DNS 守护快照路径")
	}
	// 修改解析器需要管理员权限，恢复同样需要。未提升时必须在写入前退出：
	// 否则可能只改成功一半，退出时又无法恢复，留下无法解析域名的宿主机。
	if !core.IsElevated() {
		log.Printf("dns guard: skipped, changing the host resolvers needs administrator rights (restart as administrator to enable it)")
		return fmt.Errorf("修改宿主机解析器需要 administrator 权限")
	}
	// 先清掉上次异常退出留下的记录，避免把旧的守护地址误当成用户原配置。
	// 旧记录若清不掉就停止继续覆盖，否则新快照会丢失最初的宿主基线。
	if err := restoreHostDNSResult(); err != nil {
		return &dnsGuardFailure{err: fmt.Errorf("清理旧 DNS 守护快照失败：%w", err), residual: dnsGuardSnapshotExists()}
	}
	if err := core.GuardSystemDNS(tunName, path); err != nil {
		log.Printf("dns guard: cannot point the host resolvers at the tunnel: %v", err)
		return &dnsGuardFailure{err: fmt.Errorf("写入宿主机解析器失败：%w", err), residual: dnsGuardSnapshotExists()}
	}
	// 守护地址是 TUN 的对端地址，只有隧道真正可用时才能回答。必须先用真实
	// 查询证明它可达；失败就恢复快照，宁可保留原解析路径也不能让宿主机断 DNS。
	if err := verifyGuardedDNS(); err != nil {
		log.Printf("dns guard: tunnel resolver did not answer (%v); restoring the host resolvers", err)
		rerr := restoreHostDNSResult()
		return &dnsGuardFailure{err: fmt.Errorf("TUN 解析器未通过真实查询验证：%w", err), residual: rerr != nil || dnsGuardSnapshotExists()}
	}
	// 上面的查询只能证明 IPv4 路径。仍存活或被路由器 RDNSS 重新下发的 IPv6
	// 解析器会绕过 TUN，发现后必须把接管结论标为降级，不能继续显示完全接管。
	if leak := core.LeakyIPv6Resolvers(tunName); len(leak) > 0 {
		log.Printf("dns guard: these IPv6 resolvers are still outside the tunnel and will answer behind its back: %v", leak)
		// 发现无法在本次写入后消除的残留时立即撤销全部守护，避免把宿主留在
		// “IPv4 改写、IPv6 仍泄漏”的半接管状态；若撤销本身失败，保留快照并在
		// 错误中明确标为残留。
		rerr := restoreHostDNSResult()
		return &dnsGuardFailure{err: fmt.Errorf("仍存在可能绕过隧道的 IPv6 解析器：%s", strings.Join(leak, "，")), residual: rerr != nil || dnsGuardSnapshotExists()}
	}
	log.Printf("dns guard: host resolvers now leave through the tunnel (backup in %s)", filepath.Base(path))
	return nil
}

// verifyGuardedDNS resolves a mainland name through whatever the host now uses.
// A short timeout on purpose: this runs on the connect path and must not add
// seconds to a session that is otherwise ready.
func verifyGuardedDNS() error {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var r net.Resolver
	_, err := r.LookupHost(ctx, "www.baidu.com")
	return err
}

// restoreHostDNS is idempotent: every teardown path calls it, and so does
// startup, because "no internet after quitting" from a stranded resolver is a
// worse failure than the leak it was guarding against.
func restoreHostDNS() {
	_ = restoreHostDNSResult()
}

// restoreHostDNSResult 返回恢复是否真正完成，供 guard 的失败分类与断开路径
// 共用。状态文件只要还在，就表示仍有守护地址可能留在宿主网卡上。
func restoreHostDNSResult() error {
	path := dnsGuardPath()
	if path == "" {
		return fmt.Errorf("无法定位 DNS 守护快照路径")
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := core.RestoreSystemDNS(path); err != nil {
		// Changing (and un-changing) adapter DNS needs elevation. A session
		// guarded by an elevated run can therefore be left behind by a client
		// started normally — and failing silently here is what keeps the
		// machine pointed at a tunnel that no longer exists. Ask for the one
		// elevation prompt and finish the job through the helper, same as the
		// proxy path does.
		if proxyHelperAllowed() && core.RestoreSystemDNSElevated(path) == nil {
			log.Printf("dns guard: host resolvers restored through the elevated helper")
			return nil
		}
		log.Printf("dns guard: cannot restore the host resolvers: %v", err)
		return err
	}
	log.Printf("dns guard: host resolvers restored")
	return nil
}

// dnsGuardSummary is what goes into the connect log line, so a later "DNS still
// leaks" report can be checked against what the session actually did.
func dnsGuardSummary() string {
	path := dnsGuardPath()
	if path == "" {
		return "off"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "off"
	}
	var snap core.DNSGuardSnapshot
	if json.Unmarshal(data, &snap) != nil || len(snap.Adapters) == 0 {
		return "off"
	}
	return fmt.Sprintf("on(%d adapters -> %s)", len(snap.Adapters), core.DNSGuardResolvers()[0])
}
