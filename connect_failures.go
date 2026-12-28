package main

import "errors"

var (
	// errHostOffline 表示宿主机缺少可用网络接口或公网 TCP 探测全部失败。
	errHostOffline = errors.New("本机没有连接互联网，请先联网后再试。")
	// errNoEndpointResource 只标记“扫描/候选耗尽且没有可用端点”，不能把所有
	// 连接失败都误报为端口资源不足。
	errNoEndpointResource = errors.New("端口资源没有扫描到")
)
