package main

import (
	"context"
	"net"
	"net/netip"
	"syscall"
	"time"
)

// Never fall back to the host's default route if a subnet is withdrawn.
func dialMeshBound(ctx context.Context, source netip.Addr, target netip.AddrPort) (net.Conn, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagPointToPoint == 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, addr := range addrs {
			prefix, err := netip.ParsePrefix(addr.String())
			if err != nil || prefix.Addr() != source {
				continue
			}
			d := net.Dialer{Timeout: 15 * time.Second, LocalAddr: &net.TCPAddr{IP: source.AsSlice()}, Control: func(_, _ string, c syscall.RawConn) error {
				var bindErr error
				if err := c.Control(func(fd uintptr) {
					bindErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, iface.Name)
				}); err != nil {
					return err
				}
				return bindErr
			}}
			return d.DialContext(ctx, "tcp4", target.String())
		}
	}
	return nil, syscall.ENETUNREACH
}
