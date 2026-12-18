//go:build !linux

package main

import (
	"context"
	"net"
	"net/netip"
)

func dialHeadscaleLAN(context.Context, netip.AddrPort) (net.Conn, error) {
	return nil, errHeadscaleLANInterface
}

func dialHeadscaleLANNetwork(context.Context, string, netip.AddrPort) (net.Conn, error) {
	return nil, errHeadscaleLANInterface
}
