package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"
)

// Dial a validated public address directly. Do not follow redirects, use a proxy,
// or resolve the administrator-supplied host again after checking the address.
func probeDERP(ctx context.Context, r derpRegion) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", r.Host)
	if err != nil || len(ips) == 0 {
		return errors.New("无法解析中继的公网 IPv4 地址")
	}
	ip := ips[0].Unmap()
	for _, block := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4"} {
		if netip.MustParsePrefix(block).Contains(ip) {
			return errors.New("仅支持公网中继地址")
		}
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || (r.IPv4 != "" && r.IPv4 != ip.String()) {
		return errors.New("中继公网地址不匹配")
	}
	deadline, _ := ctx.Deadline()
	dialer := tls.Dialer{Config: &tls.Config{ServerName: r.Host, MinVersion: tls.VersionTLS12}}
	conn, err := dialer.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), strconv.Itoa(r.DERPPort)))
	if err != nil {
		return errors.New("DERP 连接失败，请检查域名、证书和 TCP 端口")
	}
	defer conn.Close()
	conn.SetDeadline(deadline)
	host := net.JoinHostPort(r.Host, strconv.Itoa(r.DERPPort))
	if _, err = fmt.Fprintf(conn, "GET /derp HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: DERP\r\n\r\n", host); err != nil {
		return errors.New("DERP 请求失败")
	}
	reader := bufio.NewReader(io.LimitReader(conn, 16384))
	resp, err := http.ReadResponse(reader, nil)
	if err != nil || resp.StatusCode != 101 {
		return errors.New("服务器未接受 DERP 协议升级")
	}
	// Check the DERP server-key greeting without enrolling a client.
	var hello [45]byte
	if _, err = io.ReadFull(reader, hello[:]); err != nil || hello[0] != 1 || binary.BigEndian.Uint32(hello[1:5]) < 40 || string(hello[5:13]) != "DERP🔑" {
		return errors.New("未收到 DERP 服务端公钥帧")
	}
	udp, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, uint16(r.STUNPort))))
	if err != nil {
		return errors.New("无法连接 STUN 端口")
	}
	defer udp.Close()
	udp.SetDeadline(deadline)
	// RFC 5389 Binding request with Tailscale's SOFTWARE and FINGERPRINT attributes.
	packet := []byte("\x00\x01\x00\x14\x21\x12\xa4\x42............\x80\x22\x00\x08tailnode\x80\x28\x00\x04....")
	if _, err = rand.Read(packet[8:20]); err != nil {
		return err
	}
	binary.BigEndian.PutUint32(packet[36:], crc32.ChecksumIEEE(packet[:32])^0x5354554e)
	if _, err = udp.Write(packet); err != nil {
		return errors.New("STUN 请求失败")
	}
	var reply [1024]byte
	n, err := udp.Read(reply[:])
	if err != nil || n < 32 || string(reply[:2]) != "\x01\x01" || int(binary.BigEndian.Uint16(reply[2:4])) != n-20 || string(reply[4:20]) != string(packet[4:20]) {
		return errors.New("DERP 响应正常，STUN 检测失败，请检查 UDP 端口")
	}
	return nil
}
