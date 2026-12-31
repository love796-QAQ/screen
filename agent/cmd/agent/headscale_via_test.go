package main

import (
	"net/netip"
	"testing"

	"tailscale.com/net/tsaddr"
)

func TestHeadscaleViaGrantAllowsPrivate21AndEnforcesPrivate8Limit(t *testing.T) {
	lan := netip.MustParsePrefix("192.168.8.0/21")
	via, err := tsaddr.MapVia(77, lan)
	if err != nil {
		t.Fatal(err)
	}
	routes := []netip.Prefix{via}
	udpAddr, err := tsaddr.MapVia(77, netip.MustParsePrefix("192.168.9.10/32"))
	if err != nil {
		t.Fatal(err)
	}
	udp := []netip.AddrPort{netip.AddrPortFrom(udpAddr.Addr(), 5353)}
	if !validHeadscaleViaGrant(routes, udp) {
		t.Fatal("private /21 and in-range UDP grant were rejected")
	}
	outside, err := tsaddr.MapVia(77, netip.MustParsePrefix("192.168.16.10/32"))
	if err != nil {
		t.Fatal(err)
	}
	if validHeadscaleViaGrant(routes, []netip.AddrPort{netip.AddrPortFrom(outside.Addr(), 5353)}) {
		t.Fatal("UDP grant outside the approved private ranges was accepted")
	}
	private8, err := tsaddr.MapVia(77, netip.MustParsePrefix("10.0.0.0/8"))
	if err != nil {
		t.Fatal(err)
	}
	if !validHeadscaleViaGrant([]netip.Prefix{private8}, nil) {
		t.Fatal("private /8 route was rejected")
	}
	unsafe172, err := tsaddr.MapVia(77, netip.MustParsePrefix("172.16.0.0/8"))
	if err != nil {
		t.Fatal(err)
	}
	if validHeadscaleViaGrant([]netip.Prefix{unsafe172}, nil) {
		t.Fatal("172.16/8 route extending outside RFC1918 was accepted")
	}
	private172, err := tsaddr.MapVia(77, netip.MustParsePrefix("172.16.0.0/12"))
	if err != nil {
		t.Fatal(err)
	}
	if !validHeadscaleViaGrant([]netip.Prefix{private172}, nil) {
		t.Fatal("private 172.16/12 route was rejected")
	}
	broader, err := tsaddr.MapVia(77, netip.MustParsePrefix("10.0.0.0/7"))
	if err != nil {
		t.Fatal(err)
	}
	if validHeadscaleViaGrant([]netip.Prefix{broader}, nil) {
		t.Fatal("route broader than private /8 was accepted")
	}
}
