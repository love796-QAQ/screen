//go:build linux

package main

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

func headscaleInterfaceControl(name string) func(string, string, syscall.RawConn) error {
	return func(_, _ string, conn syscall.RawConn) error {
		var bindErr error
		if err := conn.Control(func(fd uintptr) { bindErr = unix.BindToDevice(int(fd), name) }); err != nil {
			return err
		}
		return bindErr
	}
}

func dialHeadscaleLAN(ctx context.Context, target netip.AddrPort) (net.Conn, error) {
	return dialHeadscaleLANNetwork(ctx, "tcp4", target)
}

func dialHeadscaleLANNetwork(ctx context.Context, network string, target netip.AddrPort) (net.Conn, error) {
	output, err := exec.CommandContext(ctx, "ip", "-json", "-4", "route", "get", target.Addr().String()).Output()
	var routes []struct {
		Dev     string `json:"dev"`
		Gateway string `json:"gateway"`
		Type    string `json:"type"`
	}
	if err != nil || json.Unmarshal(output, &routes) != nil || len(routes) != 1 || routes[0].Dev == "" ||
		routes[0].Gateway != "" || (routes[0].Type != "" && routes[0].Type != "unicast") ||
		routes[0].Dev == "tailscale0" {
		return nil, errHeadscaleLANInterface
	}
	iface, err := net.InterfaceByName(routes[0].Dev)
	if err != nil || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 ||
		!headscaleInterfaceContains(iface, target.Addr(), false) {
		return nil, errHeadscaleLANInterface
	}
	dialer := net.Dialer{Control: headscaleInterfaceControl(iface.Name)}
	return dialer.DialContext(ctx, network, target.String())
}

func headscaleInterfaceContains(iface *net.Interface, addr netip.Addr, exact bool) bool {
	addrs, err := iface.Addrs()
	if err != nil {
		return false
	}
	for _, local := range addrs {
		prefix, err := netip.ParsePrefix(local.String())
		if err != nil || !prefix.Addr().Is4() {
			continue
		}
		if exact && prefix.Addr() == addr || !exact && prefix.Addr() != addr && prefix.Contains(addr) {
			return true
		}
	}
	return false
}
