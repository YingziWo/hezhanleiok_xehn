package main

// connectFace 返回首页大按钮与左侧状态栏共用的显示分类，避免两处分别根据
// connected、proxyLost 等字段推断而出现一边说已连接、一边说直连。
func (m *natModel) connectFace() connectFace {
	if m == nil {
		return connectFaceIdle
	}
	return classifyConnectFace(connectFaceInput{
		connected:    m.connected,
		connecting:   m.connecting,
		working:      m.working,
		cancelling:   m.cancelling,
		captureReady: m.status.CaptureReady,
		proxyLost:    m.proxyLost,
	})
}
