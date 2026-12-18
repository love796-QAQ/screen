//go:build !linux

package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
)

func dialMeshBound(context.Context, netip.Addr, netip.AddrPort) (net.Conn, error) {
	return nil, errors.New("client sharing requires a Linux management server")
}
