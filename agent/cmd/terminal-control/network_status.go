package main

import (
	"context"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

type activeNetworkInterface struct {
	Device    string   `json:"device"`
	WiFi      bool     `json:"wifi"`
	Addresses []string `json:"addresses,omitempty"`
	Masks     []string `json:"masks,omitempty"`
	Gateways  []string `json:"gateways,omitempty"`
	DNS       []string `json:"dns,omitempty"`
}

func readActiveNetworkStatus(ctx context.Context, devices []map[string]string) ([]*activeNetworkInterface, []string) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addresses, _ := exec.CommandContext(ctx, "ip", "-o", "-4", "addr", "show", "scope", "global").Output()
	routes, _ := exec.CommandContext(ctx, "ip", "-4", "route", "show", "default").Output()
	resolver, _ := os.ReadFile("/etc/resolv.conf")
	return parseActiveNetworkStatus(string(addresses), string(routes), string(resolver), devices)
}

// Match collect_network_status in the local settings. Kernel addresses and
// routes determine which interfaces are active, even when nmcli lacks an address.
func parseActiveNetworkStatus(addresses, routes, resolver string, devices []map[string]string) ([]*activeNetworkInterface, []string) {
	profiles := make(map[string]map[string]string, len(devices))
	for _, device := range devices {
		profiles[device["device"]] = device
	}
	interfaces := []*activeNetworkInterface{}
	byName := map[string]*activeNetworkInterface{}
	getInterface := func(name string) *activeNetworkInterface {
		name, _, _ = strings.Cut(name, "@")
		profile := profiles[name]
		mode, hasMode := profile["wifiMode"]
		if name == "" || name == "tailscale0" || mode == "ap" {
			return nil
		}
		if iface := byName[name]; iface != nil {
			return iface
		}
		connected := strings.HasPrefix(profile["state"], "connected")
		if code, _, _ := strings.Cut(profile["deviceState"], " "); code != "" {
			connected = code == "100"
		}
		iface := &activeNetworkInterface{Device: name, WiFi: connected && hasMode && (mode == "" || mode == "infrastructure")}
		for _, dns := range strings.Split(profile["dns"], ",") {
			iface.DNS = appendNetworkValue(iface.DNS, strings.TrimSpace(dns))
		}
		interfaces = append(interfaces, iface)
		byName[name] = iface
		return iface
	}
	for _, line := range strings.Split(addresses, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || fields[2] != "inet" {
			continue
		}
		_, subnet, err := net.ParseCIDR(fields[3])
		if err != nil || len(subnet.Mask) != net.IPv4len {
			continue
		}
		if iface := getInterface(fields[1]); iface != nil {
			iface.Addresses = appendNetworkValue(iface.Addresses, fields[3])
			iface.Masks = appendNetworkValue(iface.Masks, net.IP(subnet.Mask).String())
		}
	}
	for _, line := range strings.Split(routes, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "default" {
			continue
		}
		device := slices.Index(fields, "dev")
		if device < 0 || device+1 >= len(fields) {
			continue
		}
		if iface := getInterface(fields[device+1]); iface != nil {
			if gateway := slices.Index(fields, "via"); gateway >= 0 && gateway+1 < len(fields) {
				iface.Gateways = appendNetworkValue(iface.Gateways, fields[gateway+1])
			}
		}
	}
	for _, iface := range interfaces {
		if len(iface.DNS) > 0 {
			return interfaces, nil
		}
	}
	var systemDNS []string
	for _, line := range strings.Split(resolver, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "nameserver" {
			systemDNS = appendNetworkValue(systemDNS, fields[1])
		}
	}
	return interfaces, systemDNS
}

func appendNetworkValue(values []string, value string) []string {
	if value != "" && !slices.Contains(values, value) {
		return append(values, value)
	}
	return values
}
