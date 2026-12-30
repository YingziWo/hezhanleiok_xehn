package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// dnsGuardOps 把真实的 netsh 写入与恢复抽象成可注入操作，测试可在不触碰
// 本机网卡的情况下精确模拟“第二个适配器失败”“回滚也失败”等事务边界。
type dnsGuardOps struct {
	setV4     func(alias string, oldServers, newServers []string) error
	setV6     func(alias string, oldServers, newServers []string) error
	restoreV4 func(DNSGuardAdapter) error
	restoreV6 func(DNSGuardAdapter) error
	flush     func()
}

func realDNSGuardOps() dnsGuardOps {
	return dnsGuardOps{
		setV4: setAdapterDNS,
		setV6: setAdapterDNSv6,
		restoreV4: func(a DNSGuardAdapter) error {
			if a.Static {
				return setAdapterDNS(a.Alias, dnsGuardResolvers, a.Servers)
			}
			return resetAdapterDNS(a.Alias)
		},
		restoreV6: func(a DNSGuardAdapter) error {
			if a.V6Static && len(a.V6Servers) > 0 {
				return setAdapterDNSv6(a.Alias, dnsGuardResolversV6, a.V6Servers)
			}
			return resetAdapterDNSv6(a.Alias)
		},
		flush: flushDNS,
	}
}

type dnsGuardChanged struct {
	adapter DNSGuardAdapter
	v4      bool
	v6      bool
}

// writeDNSGuardSnapshot 先写临时文件再原子替换，避免断电时把唯一恢复记录
// 截成空文件；原子性只作用于本程序状态文件，不触碰网络配置。
func writeDNSGuardSnapshot(path string, snap DNSGuardSnapshot) error {
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}

func restoreDNSGuardFields(a DNSGuardAdapter, v4, v6 bool, ops dnsGuardOps) error {
	var errs []error
	if v4 {
		if err := ops.restoreV4(a); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a.Alias, err))
		}
	}
	if v6 {
		if err := ops.restoreV6(a); err != nil {
			errs = append(errs, fmt.Errorf("%s (IPv6): %w", a.Alias, err))
		}
	}
	return errors.Join(errs...)
}

// rollbackDNSGuardChanges 逆序撤销已经尝试过的字段。调用方在调用 set 前即
// 记录字段，因为 setAdapterDNSFamily 可能已写入主 DNS 后才在追加步骤失败；
// 仅按“返回成功”记录会漏掉这种半写入状态。
func rollbackDNSGuardChanges(changed []dnsGuardChanged, ops dnsGuardOps) error {
	var errs []error
	for i := len(changed) - 1; i >= 0; i-- {
		if err := restoreDNSGuardFields(changed[i].adapter, changed[i].v4, changed[i].v6, ops); err != nil {
			errs = append(errs, err)
		}
	}
	ops.flush()
	return errors.Join(errs...)
}

// applyDNSGuardSnapshot 在记录落盘后逐适配器写入；任一字段失败都立即回滚
// 本次所有已尝试字段。完整回滚后删除快照，回滚也失败则保留快照供重连、
// helper 或下次启动继续恢复，绝不让“半守护”状态失去原始基线。
func applyDNSGuardSnapshot(snap DNSGuardSnapshot, statePath string, ops dnsGuardOps) error {
	if len(snap.Adapters) == 0 {
		return nil
	}
	if err := writeDNSGuardSnapshot(statePath, snap); err != nil {
		return err
	}
	var changed []dnsGuardChanged
	for _, a := range snap.Adapters {
		if len(a.Servers) > 0 {
			changed = append(changed, dnsGuardChanged{adapter: a, v4: true})
			if err := ops.setV4(a.Alias, a.Servers, dnsGuardResolvers); err != nil {
				rollbackErr := rollbackDNSGuardChanges(changed, ops)
				if rollbackErr == nil {
					_ = os.Remove(statePath)
					return fmt.Errorf("%s: %w（已回滚本次修改）", a.Alias, err)
				}
				return errors.Join(fmt.Errorf("%s: %w", a.Alias, err), fmt.Errorf("回滚未完成：%w", rollbackErr))
			}
		}
		if a.V6Guarded {
			changed = append(changed, dnsGuardChanged{adapter: a, v6: true})
			if err := ops.setV6(a.Alias, a.V6Servers, dnsGuardResolversV6); err != nil {
				rollbackErr := rollbackDNSGuardChanges(changed, ops)
				if rollbackErr == nil {
					_ = os.Remove(statePath)
					return fmt.Errorf("%s (IPv6): %w（已回滚本次修改）", a.Alias, err)
				}
				return errors.Join(fmt.Errorf("%s (IPv6): %w", a.Alias, err), fmt.Errorf("回滚未完成：%w", rollbackErr))
			}
		}
	}
	ops.flush()
	return nil
}
