package egress

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The CONNECT-rewrite shim is only used with MASQUE_UPSTREAM_PROXY (networks
// that force an HTTP proxy). usque's HTTP/2 path CONNECTs to the connect-URI
// authority (cloudflareaccess.com:443); the proxy resolves that to a regular
// Cloudflare Access backend and usque's endpoint pinning fails. Rewriting the
// CONNECT target to the MASQUE endpoint IP from the usque config fixes it.

var shimRewriteHosts = map[string]bool{"cloudflareaccess.com": true}

// endpointIP is the MASQUE endpoint from the active slot (any slot as a
// fallback: endpoints are shared across registrations).
func (e *Egress) endpointIP() string {
	slot := e.LoadState().ActiveSlot
	for _, p := range []string{e.SlotConfig(slot), e.SlotConfig(OtherSlot(slot))} {
		var doc map[string]any
		if readJSON(p, &doc) != nil {
			continue
		}
		for _, k := range []string{"endpoint_h2_v4", "endpoint_v4"} {
			if v, _ := doc[k].(string); strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
	}
	return ""
}

// RewriteTarget returns the CONNECT target after the rewrite.
func RewriteTarget(host string, port int, endpoint string) (string, int) {
	if endpoint != "" && shimRewriteHosts[strings.ToLower(host)] {
		return endpoint, port
	}
	return host, port
}

// ParseUpstreamProxy returns host:port from http://[user@]host:port[/].
func ParseUpstreamProxy(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		u, err = url.Parse("http://" + strings.TrimSpace(raw))
		if err != nil {
			return ""
		}
	}
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "3128")
	}
	return host
}

// ServeShim accepts CONNECTs from usque and forwards them to the upstream proxy.
func ServeShim(ln net.Listener, upstream string, e *Egress) {
	up := ParseUpstreamProxy(upstream)
	logEvent("shim_start", "listen", ln.Addr().String(), "upstream", up)
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go shimHandle(conn, up, e)
	}
}

func shimHandle(client net.Conn, upstream string, e *Egress) {
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(30 * time.Second))
	br := bufio.NewReader(client)
	line, err := br.ReadString('\n')
	if err != nil {
		return
	}
	parts := strings.Fields(line)
	if len(parts) < 2 || !strings.EqualFold(parts[0], "CONNECT") {
		_, _ = io.WriteString(client, "HTTP/1.1 400 Bad Request\r\n\r\n")
		return
	}
	for {
		l, err := br.ReadString('\n')
		if err != nil {
			return
		}
		if l == "\r\n" || l == "\n" {
			break
		}
	}
	host, ps, err := net.SplitHostPort(parts[1])
	if err != nil {
		host, ps = parts[1], "443"
	}
	port, _ := strconv.Atoi(ps)
	host, port = RewriteTarget(host, port, e.endpointIP())
	target := net.JoinHostPort(host, strconv.Itoa(port))

	up, err := net.DialTimeout("tcp", upstream, 30*time.Second)
	if err != nil {
		_, _ = io.WriteString(client, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
		return
	}
	defer up.Close()
	_ = up.SetDeadline(time.Now().Add(30 * time.Second))
	fmt.Fprintf(up, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	ubr := bufio.NewReader(up)
	status, err := ubr.ReadString('\n')
	if err != nil || !strings.Contains(status, " 200") {
		_, _ = io.WriteString(client, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
		return
	}
	for {
		l, err := ubr.ReadString('\n')
		if err != nil {
			return
		}
		if l == "\r\n" || l == "\n" {
			break
		}
	}
	_, _ = io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n")
	_ = client.SetDeadline(time.Time{})
	_ = up.SetDeadline(time.Time{})
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, br); done <- struct{}{} }()
	go func() { _, _ = io.Copy(client, ubr); done <- struct{}{} }()
	<-done
}
