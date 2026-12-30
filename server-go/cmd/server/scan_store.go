package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net"
	"sort"
	"strings"
	"time"
)

func (a *app) recordDiscoveryEvent(ctx context.Context, deviceID, scanTaskID, eventType string, oldValue, newValue any) {
	oldJSON, err := json.Marshal(oldValue)
	if err != nil {
		return
	}
	newJSON, err := json.Marshal(newValue)
	if err != nil {
		return
	}
	_, _ = a.db.ExecContext(ctx, `INSERT INTO device_discovery_events(device_id,scan_task_id,event_type,old_value,new_value) VALUES($1::uuid,NULLIF($2,'')::uuid,$3,$4::jsonb,$5::jsonb)`, deviceID, scanTaskID, eventType, string(oldJSON), string(newJSON))
}

func (a *app) observeDiscoveredService(ctx context.Context, deviceID, scanTaskID, kind, protocol string, port int) {
	var prior string
	err := a.db.QueryRowContext(ctx, `SELECT status FROM device_discovered_services WHERE device_id=$1::uuid AND service_kind=$2 AND protocol=$3 AND port=$4`, deviceID, kind, protocol, port).Scan(&prior)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return
	}
	missing := errors.Is(err, sql.ErrNoRows)
	_, err = a.db.ExecContext(ctx, `INSERT INTO device_discovered_services(device_id,service_kind,protocol,port,status) VALUES($1::uuid,$2,$3,$4,'online') ON CONFLICT(device_id,service_kind,protocol,port) DO UPDATE SET last_seen_at=now(),status='online',status_changed_at=CASE WHEN device_discovered_services.status <> 'online' THEN now() ELSE device_discovered_services.status_changed_at END`, deviceID, kind, protocol, port)
	if err != nil {
		return
	}
	if missing || prior != "online" {
		a.recordDiscoveryEvent(ctx, deviceID, scanTaskID, kind+"_service_online", map[string]any{"status": prior}, map[string]any{"protocol": protocol, "port": port, "status": "online"})
	}
}

func isDiscoveredWebPort(port int) bool {
	switch port {
	case 80, 443, 8000, 8080, 8443, 8888:
		return true
	default:
		return false
	}
}

func hasScanPort(ports map[int]struct{}, port int) bool {
	_, ok := ports[port]
	return ok
}

func (a *app) markDiscoveredServicesOffline(ctx context.Context, gatewayID, scanTaskID, scope string, started time.Time) {
	q := `UPDATE device_discovered_services s SET status='offline',status_changed_at=now() FROM devices d JOIN gateways g ON g.id=d.gateway_id WHERE s.device_id=d.id AND g.gateway_id=$1 AND s.status <> 'offline' AND s.last_seen_at < $2`
	args := []any{gatewayID, started}
	if scope != "" {
		q += ` AND d.current_ip <<= $3::cidr`
		args = append(args, scope)
	} else {
		q += ` AND EXISTS (SELECT 1 FROM gateway_allowed_networks n WHERE n.gateway_id=g.id AND d.current_ip <<= n.cidr)`
	}
	q += ` RETURNING s.device_id::text,s.service_kind,s.protocol,s.port`
	rows, err := a.db.QueryContext(ctx, q, args...)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var deviceID, kind, protocol string
		var port int
		if rows.Scan(&deviceID, &kind, &protocol, &port) == nil {
			a.recordDiscoveryEvent(ctx, deviceID, scanTaskID, kind+"_service_offline", map[string]any{"protocol": protocol, "port": port, "status": "online"}, map[string]any{"status": "offline"})
		}
	}
}

func (a *app) markDevicesOffline(ctx context.Context, gatewayID, scanTaskID, scope string, started time.Time) {
	q := `UPDATE devices d SET status='offline',status_changed_at=now() FROM gateways g WHERE d.gateway_id=g.id AND g.gateway_id=$1 AND d.last_seen_at < $2 AND d.status <> 'offline'`
	args := []any{gatewayID, started}
	if scope != "" {
		q += ` AND d.current_ip <<= $3::cidr`
		args = append(args, scope)
	} else {
		q += ` AND EXISTS (SELECT 1 FROM gateway_allowed_networks n WHERE n.gateway_id=g.id AND d.current_ip <<= n.cidr)`
	}
	q += ` RETURNING d.id::text`
	rows, err := a.db.QueryContext(ctx, q, args...)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var deviceID string
		if rows.Scan(&deviceID) == nil {
			a.recordDiscoveryEvent(ctx, deviceID, scanTaskID, "offline", map[string]any{"status": "online"}, map[string]any{"status": "offline"})
		}
	}
}
func (a *app) saveScanResult(ctx context.Context, gatewayID string, m scanResultMessage) {
	if a.db == nil {
		return
	}
	var started time.Time
	var scope sql.NullString
	var taskPortsRaw string
	hosts := make(map[string]struct{}, len(m.Results))
	servicesFound := 0
	for _, result := range m.Results {
		if net.ParseIP(result.IP) != nil && (result.Reachable || result.Open) {
			hosts[result.IP] = struct{}{}
		}
		if result.Open && result.Port >= 1 && result.Port <= 65535 {
			servicesFound++
		}
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `UPDATE network_scan_tasks SET status='completed',finished_at=now(),hosts_found=$3,services_found=$4 WHERE id=$1::uuid AND status='running' AND gateway_id=(SELECT id FROM gateways WHERE gateway_id=$2) RETURNING started_at,scope::text,COALESCE(scan_ports::text,'{}')`, m.TaskID, gatewayID, len(hosts), servicesFound).Scan(&started, &scope, &taskPortsRaw)
	if err != nil {
		log.Printf("save scan result update task %s gateway %s: %v", m.TaskID, gatewayID, err)
		return
	}
	if err := a.saveScanResultHistory(ctx, tx, m); err != nil {
		log.Printf("save scan result history task %s gateway %s: %v", m.TaskID, gatewayID, err)
		return
	}
	if err := tx.Commit(); err != nil {
		log.Printf("save scan result commit task %s gateway %s: %v", m.TaskID, gatewayID, err)
		return
	}
	// Agent workers append results concurrently, so process one host at a time
	// and select services using the requested port order rather than result order.
	type hostObservation struct {
		ip        string
		mac       string
		reachable bool
		openPorts map[int]struct{}
		services  map[int]scanResultMessageResult
	}
	observed := make(map[string]*hostObservation)
	for _, result := range m.Results {
		if net.ParseIP(result.IP) == nil || (!result.Open && !result.Reachable) || (result.Port != 0 && (result.Port < 1 || result.Port > 65535)) {
			continue
		}
		ip := canonicalIPAddress(result.IP)
		host := observed[ip]
		if host == nil {
			host = &hostObservation{ip: ip, openPorts: make(map[int]struct{}), services: make(map[int]scanResultMessageResult)}
			observed[ip] = host
		}
		if result.MAC != "" {
			host.mac = result.MAC
		}
		host.reachable = host.reachable || result.Reachable
		if result.Open && result.Port > 0 {
			host.openPorts[result.Port] = struct{}{}
			host.services[result.Port] = result
		}
	}
	taskPorts := parseScanPorts(taskPortsRaw)
	if len(taskPorts) == 0 {
		// Compatibility for legacy tasks created before scan_ports was stored.
		taskPortSetFromResults := make(map[int]struct{})
		for _, result := range m.Results {
			if result.Open && result.Port > 0 && result.Port <= 65535 && !hasScanPort(taskPortSetFromResults, result.Port) {
				taskPorts = append(taskPorts, result.Port)
				taskPortSetFromResults[result.Port] = struct{}{}
			}
		}
		sort.Ints(taskPorts)
	}
	taskPortSet := make(map[int]struct{}, len(taskPorts))
	for _, port := range taskPorts {
		taskPortSet[port] = struct{}{}
	}
	observedIPs := make([]string, 0, len(observed))
	for ip := range observed {
		observedIPs = append(observedIPs, ip)
	}
	sort.Strings(observedIPs)
	for _, ip := range observedIPs {
		host := observed[ip]
		v := scanResultMessageResult{IP: host.ip, MAC: host.mac, Reachable: host.reachable}
		webPort, sshPort := 0, 0
		for _, port := range taskPorts {
			result, ok := host.services[port]
			if !ok {
				continue
			}
			if webPort == 0 && isDiscoveredWebPort(port) {
				webPort = port
				v.Protocol, v.Status = result.Protocol, result.Status
				v.HTTPTitle, v.HTTPServer = result.HTTPTitle, result.HTTPServer
				v.RedirectLocation, v.HTTPSCertSubject = result.RedirectLocation, result.HTTPSCertSubject
			}
			if sshPort == 0 && port == 22 {
				sshPort = port
				v.SSHBanner = result.SSHBanner
			}
		}
		if webPort > 0 {
			v.Port, v.Open = webPort, true
		} else if sshPort > 0 {
			v.Port, v.Open = sshPort, true
		} else if len(host.openPorts) > 0 {
			for _, port := range taskPorts {
				if _, ok := host.openPorts[port]; ok {
					v.Port, v.Open = port, true
					break
				}
			}
		}
		// A single host commonly exposes both Web and SSH. Match the device as a
		// Gateway-local identity before accumulating each discovered service.
		var deviceID, currentIP, currentStatus string
		var currentWebPort, currentSSHPort int
		match := `g.gateway_id=$1 AND d.current_ip=$2::inet`
		args := []any{gatewayID, host.ip}
		if v.MAC != "" {
			match = `g.gateway_id=$1 AND d.mac=$2::macaddr`
			args = []any{gatewayID, v.MAC}
		}
		err := a.db.QueryRowContext(ctx, `SELECT d.id::text,COALESCE(d.current_ip::text,''),d.status,COALESCE(d.web_port,0),COALESCE(d.ssh_port,0) FROM devices d JOIN gateways g ON g.id=d.gateway_id WHERE `+match+` ORDER BY d.last_seen_at DESC LIMIT 1`, args...).Scan(&deviceID, &currentIP, &currentStatus, &currentWebPort, &currentSSHPort)
		// A device can first be saved without a MAC and gain one from a later
		// ARP observation. Keep the existing Gateway/IP identity in that case
		// rather than creating a duplicate host and leaving the old record
		// offline. MAC remains the preferred match for DHCP IP changes.
		if err == sql.ErrNoRows && v.MAC != "" {
			err = a.db.QueryRowContext(ctx, `SELECT d.id::text,COALESCE(d.current_ip::text,''),d.status,COALESCE(d.web_port,0),COALESCE(d.ssh_port,0) FROM devices d JOIN gateways g ON g.id=d.gateway_id WHERE g.gateway_id=$1 AND d.current_ip=$2::inet ORDER BY d.last_seen_at DESC LIMIT 1`, gatewayID, host.ip).Scan(&deviceID, &currentIP, &currentStatus, &currentWebPort, &currentSSHPort)
		}
		webScanned := currentWebPort > 0 && hasScanPort(taskPortSet, currentWebPort)
		sshScanned := currentSSHPort > 0 && hasScanPort(taskPortSet, currentSSHPort)
		webOpen := webPort > 0 || currentWebPort > 0 && hasScanPort(host.openPorts, currentWebPort)
		sshOpen := sshPort > 0 || currentSSHPort > 0 && hasScanPort(host.openPorts, currentSSHPort)
		updateWeb := webPort > 0 || webScanned
		updateSSH := sshPort > 0 || sshScanned
		if webPort == 0 && webOpen {
			webPort = currentWebPort
		}
		if sshPort == 0 && sshOpen {
			sshPort = currentSSHPort
		}
		created, ipChanged := false, false
		if err == sql.ErrNoRows {
			deviceType := "tcp"
			if v.Port == 0 && v.Reachable {
				deviceType = "icmp"
			}
			err = a.db.QueryRowContext(ctx, `INSERT INTO devices(gateway_id,name,type,mac,current_ip,web_protocol,web_port,web_enabled,ssh_port,ssh_enabled,http_title,http_server,redirect_location,ssh_banner,https_cert_subject,last_seen_at) SELECT g.id,$1,$2,NULLIF($3,'')::macaddr,$4::inet,NULLIF($7,''),NULLIF($5,0),$5>0,NULLIF($6,0),$6>0,NULLIF($9,''),NULLIF($10,''),NULLIF($11,''),NULLIF($12,''),NULLIF($13,''),now() FROM gateways g WHERE g.gateway_id=$8 RETURNING id::text`, host.ip, deviceType, v.MAC, host.ip, webPort, sshPort, v.Protocol, gatewayID, v.HTTPTitle, v.HTTPServer, v.RedirectLocation, v.SSHBanner, v.HTTPSCertSubject).Scan(&deviceID)
			created = err == nil
		} else if err == nil {
			// PostgreSQL renders an inet column as address/prefix (for example
			// 192.168.1.13/32), whereas Agent scan reports are plain addresses.
			// Compare canonical addresses so an unchanged host does not generate a
			// false DHCP/IP-change history entry on every scan.
			currentIP = canonicalIPAddress(currentIP)
			reportedIP := canonicalIPAddress(host.ip)
			ipChanged = currentIP != "" && currentIP != reportedIP
			_, err = a.db.ExecContext(ctx, `UPDATE devices SET current_ip=$2::inet,last_ip=CASE WHEN current_ip IS DISTINCT FROM $2::inet THEN current_ip ELSE last_ip END,last_seen_at=now(),status='online',status_changed_at=CASE WHEN status IS DISTINCT FROM 'online' THEN now() ELSE status_changed_at END,type=CASE WHEN type='icmp' AND $4 THEN 'tcp' ELSE type END,web_protocol=CASE WHEN web_settings_manual OR is_fixed OR NOT $5 OR $6=0 OR $11='' THEN web_protocol ELSE $11 END,web_port=CASE WHEN web_settings_manual OR is_fixed OR NOT $5 OR $6=0 THEN web_port ELSE $6 END,web_enabled=CASE WHEN web_settings_manual OR is_fixed OR NOT $5 THEN web_enabled ELSE $7 END,ssh_port=CASE WHEN ssh_settings_manual OR is_fixed OR NOT $8 OR $9=0 THEN ssh_port ELSE $9 END,ssh_enabled=CASE WHEN ssh_settings_manual OR is_fixed OR NOT $8 THEN ssh_enabled ELSE $10 END,name=COALESCE(NULLIF(name,''),$3),http_title=COALESCE(NULLIF($12,''),http_title),http_server=COALESCE(NULLIF($13,''),http_server),redirect_location=COALESCE(NULLIF($14,''),redirect_location),ssh_banner=COALESCE(NULLIF($15,''),ssh_banner),https_cert_subject=COALESCE(NULLIF($16,''),https_cert_subject) WHERE id=$1::uuid`, deviceID, host.ip, host.ip, v.Port > 0, updateWeb, webPort, webOpen, updateSSH, sshPort, sshOpen, v.Protocol, v.HTTPTitle, v.HTTPServer, v.RedirectLocation, v.SSHBanner, v.HTTPSCertSubject)
		}
		if err == nil && deviceID != "" {
			if created {
				a.recordDiscoveryEvent(ctx, deviceID, m.TaskID, "discovered", nil, map[string]any{"ip": v.IP, "mac": v.MAC})
			}
			if ipChanged {
				_, _ = a.db.ExecContext(ctx, `INSERT INTO device_ip_history(device_id,ip) VALUES($1::uuid,$2::inet)`, deviceID, v.IP)
				a.recordDiscoveryEvent(ctx, deviceID, m.TaskID, "ip_changed", map[string]any{"ip": currentIP}, map[string]any{"ip": canonicalIPAddress(v.IP)})
			}
			if !created && currentStatus != "online" {
				a.recordDiscoveryEvent(ctx, deviceID, m.TaskID, "online", map[string]any{"status": currentStatus}, map[string]any{"status": "online"})
			}
			for _, port := range taskPorts {
				result, exists := host.services[port]
				if !exists {
					continue
				}
				if isDiscoveredWebPort(port) {
					a.observeDiscoveredService(ctx, deviceID, m.TaskID, "web", result.Protocol, port)
				} else if port == 22 {
					a.observeDiscoveredService(ctx, deviceID, m.TaskID, "ssh", "ssh", port)
				}
			}
		}
	}
	completedScope := ""
	if scope.Valid {
		completedScope = scope.String
	}
	a.markDiscoveredServicesOffline(ctx, gatewayID, m.TaskID, completedScope, started)
	a.markDevicesOffline(ctx, gatewayID, m.TaskID, completedScope, started)
}

// failGatewayScan accepts an Agent error only for that Agent's own running
// task. A task id alone is not an authorization boundary between gateways.
func (a *app) failGatewayScan(ctx context.Context, gatewayID, taskID string) {
	if a.db == nil || gatewayID == "" || taskID == "" {
		return
	}
	_, _ = a.db.ExecContext(ctx, `UPDATE network_scan_tasks SET status='failed',finished_at=now() WHERE id=$1::uuid AND status='running' AND gateway_id=(SELECT id FROM gateways WHERE gateway_id=$2)`, taskID, gatewayID)
}

func canonicalIPAddress(value string) string {
	value = strings.TrimSpace(value)
	if ip, _, err := net.ParseCIDR(value); err == nil {
		return ip.String()
	}
	if ip := net.ParseIP(value); ip != nil {
		return ip.String()
	}
	return value
}

// saveScanResultHistory keeps a per-task snapshot separate from the mutable
// current device state. It is called in the transaction that marks the task
// completed, so a completed scan is always available for later inspection.
func (a *app) saveScanResultHistory(ctx context.Context, tx *sql.Tx, m scanResultMessage) error {
	type service struct {
		port                                                           int
		protocol, status, title, server, redirect, banner, certificate string
	}
	type host struct {
		ip, mac   string
		reachable bool
		services  map[int]service
	}
	hosts := map[string]*host{}
	for _, result := range m.Results {
		if net.ParseIP(result.IP) == nil || (!result.Open && !result.Reachable) || (result.Port != 0 && (result.Port < 1 || result.Port > 65535)) {
			continue
		}
		ip := canonicalIPAddress(result.IP)
		entry := hosts[ip]
		if entry == nil {
			entry = &host{ip: ip, services: map[int]service{}}
			hosts[ip] = entry
		}
		if result.MAC != "" {
			entry.mac = result.MAC
		}
		entry.reachable = entry.reachable || result.Reachable
		if result.Open && result.Port > 0 {
			entry.services[result.Port] = service{result.Port, result.Protocol, result.Status, result.HTTPTitle, result.HTTPServer, result.RedirectLocation, result.SSHBanner, result.HTTPSCertSubject}
		}
	}
	for _, item := range hosts {
		var hostID string
		if err := tx.QueryRowContext(ctx, `INSERT INTO network_scan_hosts(scan_task_id,ip,mac,reachable) VALUES($1::uuid,$2::inet,NULLIF($3,'')::macaddr,$4) RETURNING id::text`, m.TaskID, item.ip, item.mac, item.reachable).Scan(&hostID); err != nil {
			return err
		}
		for _, itemService := range item.services {
			if _, err := tx.ExecContext(ctx, `INSERT INTO network_scan_services(scan_host_id,port,protocol,status,http_title,http_server,redirect_location,ssh_banner,https_cert_subject) VALUES($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9)`, hostID, itemService.port, itemService.protocol, itemService.status, itemService.title, itemService.server, itemService.redirect, itemService.banner, itemService.certificate); err != nil {
				return err
			}
		}
	}
	return nil
}
