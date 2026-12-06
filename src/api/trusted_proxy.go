package api

import (
	"fmt"
	"net"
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

// ginTrustedProxies returns the entries as gin must receive them to read them
// the way parseTrustedProxySet does. gin 1.9.1 gives a bare address the IPv4
// length when it converts to IPv4, so "::ffff:172.30.0.5" became the IPv6
// prefix "::/32" and the proxy itself was not trusted. A bare address that
// converts to IPv4 is passed in IPv4 form; everything else is passed as written.
func ginTrustedProxies(entries []string) []string {
	out := make([]string, 0, len(entries))
	for _, rawEntry := range entries {
		entry := strings.TrimSpace(rawEntry)
		if entry == "" {
			continue
		}
		if ip := net.ParseIP(entry); ip != nil {
			if ipv4 := ip.To4(); ipv4 != nil {
				entry = ipv4.String()
			}
		}
		out = append(out, entry)
	}
	return out
}

func (proxies trustedProxySet) containsRemoteAddress(remoteAddress string) bool {
	host := remoteAddress
	if parsedHost, _, err := net.SplitHostPort(remoteAddress); err == nil {
		host = parsedHost
	}
	host = strings.Trim(host, "[]")
	if zoneIndex := strings.LastIndex(host, "%"); zoneIndex >= 0 {
		host = host[:zoneIndex]
	}

	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, proxy := range proxies {
		if proxy.Contains(ip) {
			return true
		}
	}
	return false
}
