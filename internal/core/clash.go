package core

import (
	"fmt"
	"net"
	"strings"

	"linkfusion/internal/config"
)

// ClashConfig returns the lines to add to a Clash / Mihomo configuration
// so that its connections to proxy servers go through LinkFusion's SOCKS5
// port and are spread over every link ("dialer-proxy").
func ClashConfig(cfg config.Config) (string, error) {
	if cfg.Socks == "" {
		return "", fmt.Errorf("the SOCKS5 proxy is off; turn it on in settings first")
	}
	host, port, err := net.SplitHostPort(cfg.Socks)
	if err != nil {
		return "", err
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `# LinkFusion 联动：Clash / Mihomo 连代理节点的流量经过 LinkFusion，
# 分散到多条网络上。在 Clash 配置里做两处修改：

# 1. 在 proxies: 里加入 LinkFusion（端口与 LinkFusion 设置中的 SOCKS5 一致）
proxies:
  - name: LinkFusion
    type: socks5
    server: %s
    port: %s
    udp: true

# 2. 让节点通过它连接，二选一：
#  a) 手写的节点：在每个节点下加一行
#       dialer-proxy: LinkFusion
#  b) 订阅（proxy-providers）里的节点：在每个 provider 下加
#       override:
#         dialer-proxy: LinkFusion
#
# 例：
# proxy-providers:
#   my-sub:
#     type: http
#     url: "https://example.com/sub"
#     override:
#       dialer-proxy: LinkFusion

# 注意：
# - 只用 Mihomo（Clash Meta）内核支持 dialer-proxy；原版 Clash 不支持。
# - 一个节点连接只会走一条线路；同时开多个连接（多线程下载、多个网页）才能叠加。
# - 不要同时开 Clash 的 TUN 和 LinkFusion 的虚拟网卡模式，二者会互相冲突。
`, host, port)
	return b.String(), nil
}
