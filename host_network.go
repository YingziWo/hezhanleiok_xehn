package main

import (
	"context"
	"fmt"
	"net"
	"time"
)

var (
	hostListInterfaces = net.Interfaces
	hostListAddrs      = net.InterfaceAddrs
	hostDialInternet   = func(ctx context.Context, target string) error {
		d := net.Dialer{}
		conn, err := d.DialContext(ctx, "tcp", target)
		if err == nil {
			_ = conn.Close()
		}
		return err
	}
	hostInternetTargets = []string{
		"1.1.1.1:443",
		"8.8.8.8:443",
		"[2606:4700:4700::1111]:443",
		"223.5.5.5:443",
	}
)

// usableHostAddress 只把非回环、非链路本地的单播地址视为可用网络资源。
// 169.254.x.x、fe80:: 等自动地址在断网时仍可能存在，不能据此开始扫描。
func usableHostAddress(addrs []net.Addr) bool {
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip := ipn.IP
		if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || !ip.IsGlobalUnicast() {
			continue
		}
		return true
	}
	return false
}

func hasUsableHostInterface(ifaces []net.Interface, addrs []net.Addr) bool {
	if !usableHostAddress(addrs) {
		return false
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp != 0 && iface.Flags&net.FlagLoopback == 0 {
			return true
		}
	}
	return false
}

// ensureHostOnline 在注册/扫描前快速排除断网主机。先检查活动接口和有效单播
// 地址，断网时不做任何外网请求；接口存在时再并行探测少量 TCP 目标，首个成功
// 即视为在线，全部失败或两秒预算耗尽则返回 errHostOffline。
func ensureHostOnline(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ifaces, err := hostListInterfaces()
	if err != nil || len(ifaces) == 0 {
		return fmt.Errorf("%w", errHostOffline)
	}
	addrs, err := hostListAddrs()
	if err != nil || !hasUsableHostInterface(ifaces, addrs) {
		return fmt.Errorf("%w", errHostOffline)
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	results := make(chan bool, len(hostInternetTargets))
	for _, target := range hostInternetTargets {
		go func(target string) {
			results <- hostDialInternet(probeCtx, target) == nil
		}(target)
	}
	for range hostInternetTargets {
		select {
		case ok := <-results:
			if ok {
				return nil
			}
		case <-probeCtx.Done():
			if err := ctx.Err(); err != nil {
				return err
			}
			return fmt.Errorf("%w", errHostOffline)
		}
	}
	return fmt.Errorf("%w", errHostOffline)
}
