package main

// latencyProxyGroup 选择延迟探测实际使用的 mihomo 代理组。探测必须走最终
// 出口组：OpenVPN 配置只有 OPENVPN 组，并不存在旧代码固定的 WARP 组；
// Psiphon 应测 PSIPHON，订阅模式测其出口组，普通/GOOL/MASQUE 才测 WARP。
func latencyProxyGroup(st clientState) string {
	if st.OpenVPNMode {
		return mihomoOpenVPNGroup
	}
	if st.PsiphonMode {
		return mihomoExitGroup
	}
	if st.SubMode {
		return subExitGroup
	}
	return "WARP"
}
