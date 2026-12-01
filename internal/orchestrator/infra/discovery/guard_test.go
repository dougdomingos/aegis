package discovery_test

import (
	"net/netip"
	"testing"

	"dougdomingos.com/aegis/internal/orchestrator/infra/discovery"
)

func TestDiscovery_PublicAddress_WithCases_ReturnsExpected(t *testing.T) {
	cases := map[string]struct {
		addr string
		want bool
	}{
		"rfc1918 10/8":        {addr: "10.1.2.3", want: false},
		"rfc1918 172.16/12":   {addr: "172.16.0.1", want: false},
		"rfc1918 192.168/16":  {addr: "192.168.1.1", want: false},
		"ipv4 loopback":       {addr: "127.0.0.1", want: false},
		"ipv4 link-local":     {addr: "169.254.1.1", want: false},
		"ipv6 loopback":       {addr: "::1", want: false},
		"ipv6 link-local":     {addr: "fe80::1", want: false},
		"ipv6 ula":            {addr: "fd00::1", want: false},
		"ipv4 unspecified":    {addr: "0.0.0.0", want: false},
		"ipv4-mapped private": {addr: "::ffff:10.0.0.1", want: false},
		"cgnat lower bound":   {addr: "100.64.0.1", want: false},
		"cgnat upper bound":   {addr: "100.127.255.254", want: false},
		"this network 0/8":    {addr: "0.1.2.3", want: false},
		"above cgnat":         {addr: "100.128.0.1", want: true},
		"ipv4 public":         {addr: "1.1.1.1", want: true},
		"ipv6 public":         {addr: "2606:4700::1111", want: true},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			// Arrange
			addr := netip.MustParseAddr(tc.addr)

			// Act
			got := discovery.PublicAddress(addr)

			// Assert
			if got != tc.want {
				t.Errorf("PublicAddress(%s) = %v, want %v", tc.addr, got, tc.want)
			}
		})
	}
}
