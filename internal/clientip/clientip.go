package clientip

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Resolve 返回用于安全归因的客户端 IP。
// trusted 为空时保留旧的 XFF 最左项行为；trusted 非空时先验证直连代理，再从右往左解析转发链。
func Resolve(r *http.Request, trusted []netip.Prefix) string {
	direct := directAddr(r)

	// 空配置是既有部署的兼容模式：仍读取 XFF 最左项，安全依赖部署方自行保证。
	if len(trusted) == 0 {
		if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
			value := strings.TrimSpace(strings.Split(forwarded, ",")[0])
			if _, err := netip.ParseAddr(value); err == nil {
				return value
			}
		}
		return direct
	}

	peer, err := netip.ParseAddr(direct)
	if err != nil {
		return direct
	}
	peer = peer.Unmap()
	if !containsPrefix(trusted, peer) {
		// 直连方不可信时，任何转发头都可能来自客户端伪造。
		return direct
	}

	// 多行 XFF 属于同一条链，必须按接收顺序合并。
	chain := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	if chain == "" {
		return peer.String()
	}
	items := strings.Split(chain, ",")
	for i := len(items) - 1; i >= 0; i-- {
		value := strings.TrimSpace(items[i])
		addr, err := netip.ParseAddr(value)
		if err != nil {
			// 任一项非法说明整条链不可信，安全优先回退直连代理。
			return peer.String()
		}
		addr = addr.Unmap()
		if !containsPrefix(trusted, addr) || i == 0 {
			return addr.String()
		}
	}
	return peer.String()
}

// directAddr 去掉 TCP 对端端口；测试或特殊运行方式可能传入裸地址。
func directAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func containsPrefix(prefixes []netip.Prefix, addr netip.Addr) bool {
	for _, prefix := range prefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}
