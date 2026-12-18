package api

import (
	"fmt"
	"net"
	"net/http"
	"strings"
)

type trustedProxySet []*net.IPNet

func parseTrustedProxySet(entries []string) (trustedProxySet, error) {
	proxies := make(trustedProxySet, 0, len(entries))
	for _, rawEntry := range entries {
		entry := strings.TrimSpace(rawEntry)
		if entry == "" {
			continue
		}

		if ip := net.ParseIP(entry); ip != nil {
			bits := 128
			if ipv4 := ip.To4(); ipv4 != nil {
				ip = ipv4
				bits = 32
			}
			proxies = append(proxies, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			continue
		}

		ip, network, err := net.ParseCIDR(entry)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy %q: %w", entry, err)
		}
		if strings.Contains(entry, ":") && ip.To4() != nil {
			ones, _ := network.Mask.Size()
			if ones < 96 {
				return nil, fmt.Errorf("invalid trusted proxy %q: IPv4-mapped IPv6 prefixes must be /96 or longer", entry)
			}
		}
		proxies = append(proxies, network)
	}
	return proxies, nil
}

func (proxies trustedProxySet) containsRemoteAddress(remoteAddress string) bool {
	ip := remoteHost(remoteAddress)
	return ip != nil && proxies.contains(ip)
}

func remoteHost(remoteAddress string) net.IP {
	host := remoteAddress
	if parsedHost, _, err := net.SplitHostPort(remoteAddress); err == nil {
		host = parsedHost
	}
	host = strings.Trim(host, "[]")
	if zoneIndex := strings.LastIndex(host, "%"); zoneIndex >= 0 {
		host = host[:zoneIndex]
	}
	return net.ParseIP(host)
}

func (proxies trustedProxySet) contains(ip net.IP) bool {
	for _, proxy := range proxies {
		if proxy.Contains(ip) {
			return true
		}
	}
	return false
}

// clientAddress is the player's address for the owner's security e-mails, never for authentication. A forwarding
// header is read only when the peer is one of the trusted proxies, and then from the right: every proxy appends the
// address it saw, so the first hop that is not a trusted proxy is the first one a client could not have written.
// Gin's own ClientIP trusts every peer unless the engine is told otherwise, so it is not used here.
func (proxies trustedProxySet) clientAddress(r *http.Request) string {
	if r == nil {
		return ""
	}
	peer := remoteHost(r.RemoteAddr)
	if peer == nil {
		return ""
	}
	if !proxies.contains(peer) {
		return peer.String()
	}
	hops := []string{}
	for _, value := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(value, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		hop := remoteHost(strings.TrimSpace(hops[i]))
		if hop == nil {
			// A malformed hop means the rest of the chain cannot be trusted.
			break
		}
		if !proxies.contains(hop) {
			return hop.String()
		}
	}
	return peer.String()
}
