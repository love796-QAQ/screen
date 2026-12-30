package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode"
)

func (a *app) devices(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if r.Method == http.MethodPost {
		a.createFixedDevice(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if a.db == nil {
		jsonOut(w, []any{})
		return
	}
	gid := r.URL.Query().Get("gatewayId")
	p := principal(r)
	// Endpoint columns are configuration for fixed devices and a last-observed
	// convenience value for discovery records.  Return separate live discovery
	// evidence so callers never present an old port as a current scan result.
	q := `SELECT d.id::text,COALESCE(d.name,''),COALESCE(d.type,''),COALESCE(d.mac::text,''),COALESCE(d.current_ip::text,''),COALESCE(d.web_protocol,''),COALESCE(d.web_port,0),COALESCE(d.ssh_port,0),d.web_enabled,d.ssh_enabled,d.status,d.is_fixed,COALESCE(d.http_title,''),COALESCE(d.http_server,''),COALESCE(d.redirect_location,''),COALESCE(d.ssh_banner,''),COALESCE(d.https_cert_subject,''),d.last_seen_at,g.gateway_id,EXISTS(SELECT 1 FROM device_discovered_services s WHERE s.device_id=d.id AND s.service_kind='web' AND s.status='online' AND s.port=d.web_port),EXISTS(SELECT 1 FROM device_discovered_services s WHERE s.device_id=d.id AND s.service_kind='ssh' AND s.status='online' AND s.port=d.ssh_port) FROM devices d JOIN gateways g ON g.id=d.gateway_id WHERE g.deleted_at IS NULL`
	args := []any{}
	if gid != "" {
		q += ` AND g.gateway_id=$1`
		args = append(args, gid)
	}
	q += ` ORDER BY d.last_seen_at DESC`
	rows, e := a.db.QueryContext(r.Context(), q, args...)
	if e != nil {
		managementQueryError(w, e)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, n, t, mac, ip, proto, status, title, server, location, banner, subject, g string
		var fixed, webEnabled, sshEnabled, webDiscoveredOnline, sshDiscoveredOnline bool
		var wp, sp int
		var seen time.Time
		if rows.Scan(&id, &n, &t, &mac, &ip, &proto, &wp, &sp, &webEnabled, &sshEnabled, &status, &fixed, &title, &server, &location, &banner, &subject, &seen, &g, &webDiscoveredOnline, &sshDiscoveredOnline) == nil {
			allowed, _ := a.tenantDeviceAllowed(r.Context(), p.UserID, id, "device.read")
			if !allowed {
				continue
			}
			out = append(out, map[string]any{"id": id, "name": n, "type": t, "mac": mac, "currentIp": ip, "webProtocol": proto, "webPort": wp, "sshPort": sp, "webEnabled": webEnabled, "sshEnabled": sshEnabled, "webDiscoveredOnline": webDiscoveredOnline, "sshDiscoveredOnline": sshDiscoveredOnline, "status": status, "isFixed": fixed, "lastSeenAt": seen, "gatewayId": g, "httpTitle": title, "httpServer": server, "redirectLocation": location, "sshBanner": banner, "httpsCertSubject": subject})
		}
	}
	jsonOut(w, out)
}

type fixedDeviceRequest struct {
	GatewayID     string `json:"gatewayId"`
	Name          string `json:"name"`
	Type          string `json:"type"`
	IP            string `json:"ip"`
	WebPort       int    `json:"webPort"`
	SSHPort       int    `json:"sshPort"`
	WebEnabled    *bool  `json:"webEnabled"`
	WebProtocol   string `json:"webProtocol"`
	SSHEnabled    *bool  `json:"sshEnabled"`
	SSHUsername   string `json:"sshUsername"`
	SSHAuthType   string `json:"sshAuthType"`
	SSHPassword   string `json:"sshPassword"`
	SSHPrivateKey string `json:"sshPrivateKey"`
}

func fixedWebProtocol(protocol string, port int) string {
	protocol = strings.TrimSpace(protocol)
	if protocol == "http" || protocol == "https" {
		return protocol
	}
	if port == 443 || port == 8443 {
		return "https"
	}
	return "http"
}

func (a *app) saveFixedDirectSSHSettingTx(ctx context.Context, tx *sql.Tx, deviceID string, port int, username, authType, password, privateKey string, p loginSession) error {
	username, authType = strings.TrimSpace(username), strings.TrimSpace(authType)
	if port < 1 || port > 65535 || (authType != "password" && authType != "private_key") {
		return errors.New("invalid SSH settings")
	}
	if (authType == "password" && (password == "" || strings.TrimSpace(privateKey) != "")) || (authType == "private_key" && (strings.TrimSpace(privateKey) == "" || password != "")) || !validSSHCredential(username, authType, map[string]string{"password": password, "private_key": privateKey}[authType]) {
		return errors.New("invalid SSH credential")
	}
	if a.sshCipher == nil {
		return errors.New("credential encryption unavailable")
	}
	secret := password
	if authType == "private_key" {
		secret = privateKey
	}
	sealed, err := a.sshCipher.seal(secret)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ssh_connection_settings(device_id,port,identity_id,direct_username,direct_auth_type,direct_secret_ciphertext,updated_by,updated_at) VALUES($1::uuid,$2,NULL,$3,$4,$5,NULLIF($6,'')::uuid,now())`, deviceID, port, username, authType, sealed, p.UserID)
	return err
}

func (a *app) createFixedDevice(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	var v fixedDeviceRequest
	if json.NewDecoder(r.Body).Decode(&v) != nil {
		http.Error(w, "invalid device request", http.StatusBadRequest)
		return
	}
	v.GatewayID, v.Name, v.Type, v.IP = strings.TrimSpace(v.GatewayID), strings.TrimSpace(v.Name), strings.TrimSpace(v.Type), strings.TrimSpace(v.IP)
	if v.GatewayID == "" || v.IP == "" || net.ParseIP(v.IP) == nil {
		http.Error(w, "有效的网关和 IP 地址不能为空", http.StatusBadRequest)
		return
	}
	v.IP = net.ParseIP(v.IP).String()
	if v.WebPort < 0 || v.WebPort > 65535 || v.SSHPort < 0 || v.SSHPort > 65535 {
		http.Error(w, "端口必须在 1 到 65535 之间", http.StatusBadRequest)
		return
	}
	webEnabled := v.WebPort > 0
	if v.WebEnabled != nil {
		webEnabled = *v.WebEnabled
	}
	sshEnabled := v.SSHPort > 0
	if v.SSHEnabled != nil {
		sshEnabled = *v.SSHEnabled
	}
	if !webEnabled {
		if v.WebPort != 0 || strings.TrimSpace(v.WebProtocol) != "" {
			http.Error(w, "Web 未启用时不能提交 Web 配置", http.StatusBadRequest)
			return
		}
		v.WebPort = 0
	}
	if webEnabled && v.WebPort == 0 {
		http.Error(w, "请填写 Web 端口", http.StatusBadRequest)
		return
	}
	v.WebProtocol = fixedWebProtocol(v.WebProtocol, v.WebPort)
	if !sshEnabled {
		if v.SSHPort != 0 || strings.TrimSpace(v.SSHUsername) != "" || strings.TrimSpace(v.SSHAuthType) != "" || v.SSHPassword != "" || strings.TrimSpace(v.SSHPrivateKey) != "" {
			http.Error(w, "SSH 未启用时不能提交 SSH 配置", http.StatusBadRequest)
			return
		}
		v.SSHPort = 0
	}
	if sshEnabled && v.SSHPort == 0 {
		http.Error(w, "请填写 SSH 端口", http.StatusBadRequest)
		return
	}
	newSSH := v.SSHEnabled != nil && sshEnabled
	if newSSH && (v.SSHAuthType != "password" && v.SSHAuthType != "private_key") {
		http.Error(w, "请选择 SSH 认证方式", http.StatusBadRequest)
		return
	}
	p := principal(r)
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "创建固定设备失败", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(r.Context(), `SELECT pg_advisory_xact_lock(hashtext($1))`, v.GatewayID+"|"+v.IP); err != nil {
		http.Error(w, "创建固定设备失败", http.StatusServiceUnavailable)
		return
	}
	var allowed bool
	err = tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM gateways g WHERE g.gateway_id=$1 AND g.canteen_id IS NOT NULL
		AND EXISTS(SELECT 1 FROM gateway_allowed_networks n WHERE n.gateway_id=g.id AND $2::inet <<= n.cidr))`, v.GatewayID, v.IP).Scan(&allowed)
	if err != nil || !allowed {
		http.Error(w, "网关不可用或 IP 不在允许网段", http.StatusBadRequest)
		return
	}
	var duplicate bool
	if err := tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM devices d JOIN gateways g ON g.id=d.gateway_id WHERE g.gateway_id=$1 AND d.current_ip=$2::inet)`, v.GatewayID, v.IP).Scan(&duplicate); err != nil {
		http.Error(w, "检查固定设备失败", http.StatusServiceUnavailable)
		return
	}
	if duplicate {
		http.Error(w, "该网关已存在此 IP 的设备，请从现有记录管理", http.StatusConflict)
		return
	}
	var id string
	err = tx.QueryRowContext(r.Context(), `INSERT INTO devices(gateway_id,name,type,current_ip,web_protocol,web_port,web_settings_manual,web_enabled,ssh_port,ssh_settings_manual,ssh_enabled,status,is_fixed,last_seen_at)
		SELECT g.id,NULLIF($1,''),NULLIF($2,''),$3::inet,NULLIF($4,''),NULLIF($5,0),$6,$6,NULLIF($7,0),$8,$8,'offline',true,now()
		FROM gateways g WHERE g.gateway_id=$9 AND g.canteen_id IS NOT NULL RETURNING id::text`,
		v.Name, v.Type, v.IP, v.WebProtocol, v.WebPort, webEnabled, v.SSHPort, sshEnabled, v.GatewayID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "无权向该网关添加固定设备", http.StatusForbidden)
		return
	}
	if err != nil {
		http.Error(w, "创建固定设备失败", http.StatusServiceUnavailable)
		return
	}
	if newSSH {
		if err = a.saveFixedDirectSSHSettingTx(r.Context(), tx, id, v.SSHPort, v.SSHUsername, v.SSHAuthType, v.SSHPassword, v.SSHPrivateKey, p); err != nil {
			http.Error(w, "SSH 配置无效或保存失败", http.StatusBadRequest)
			return
		}
	}
	if _, err = tx.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT NULLIF($2,'')::uuid,c.school_id,g.canteen_id,g.id,$3::inet,COALESCE(NULLIF($4,0),NULLIF($5,0),0),'fixed_device_created','device_fixed_add','success',now(),now()
		FROM gateways g JOIN canteens c ON c.id=g.canteen_id WHERE g.gateway_id=$1`, v.GatewayID, p.UserID, v.IP, v.WebPort, v.SSHPort); err != nil {
		http.Error(w, "创建固定设备失败", http.StatusServiceUnavailable)
		return
	}
	if err = tx.Commit(); err != nil {
		http.Error(w, "创建固定设备失败", http.StatusServiceUnavailable)
		return
	}
	jsonOut(w, map[string]any{"id": id, "gatewayId": v.GatewayID, "isFixed": true})
}

func (a *app) deviceDetail(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", 503)
		return
	}
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/devices/"), "/")
	allowed, tenantErr := a.tenantDeviceAllowed(r.Context(), principal(r).UserID, id, "device.read")
	if tenantErr != nil {
		http.Error(w, "tenant authorization unavailable", 503)
		return
	}
	if !allowed {
		http.NotFound(w, r)
		return
	}
	if id == "" {
		http.NotFound(w, r)
		return
	}
	var v map[string]any
	var name, typ, mac, ip, lastIP, ipMode, manufacturer, model, notes, proto, status, title, server, location, banner, subject, gid string
	var fixed bool
	var wp, sp int
	var seen, firstSeen time.Time
	var webEnabled, sshEnabled bool
	e := a.db.QueryRowContext(r.Context(), `SELECT COALESCE(d.name,''),COALESCE(d.type,''),COALESCE(d.mac::text,''),COALESCE(d.current_ip::text,''),COALESCE(d.last_ip::text,''),d.ip_mode,COALESCE(d.manufacturer,''),COALESCE(d.model,''),COALESCE(d.notes,''),COALESCE(d.web_protocol,''),COALESCE(d.web_port,0),COALESCE(d.ssh_port,0),d.web_enabled,d.ssh_enabled,d.status,d.is_fixed,COALESCE(d.http_title,''),COALESCE(d.http_server,''),COALESCE(d.redirect_location,''),COALESCE(d.ssh_banner,''),COALESCE(d.https_cert_subject,''),d.first_seen_at,d.last_seen_at,g.gateway_id FROM devices d JOIN gateways g ON g.id=d.gateway_id WHERE d.id::text=$1`, id).Scan(&name, &typ, &mac, &ip, &lastIP, &ipMode, &manufacturer, &model, &notes, &proto, &wp, &sp, &webEnabled, &sshEnabled, &status, &fixed, &title, &server, &location, &banner, &subject, &firstSeen, &seen, &gid)
	if errors.Is(e, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if e != nil {
		managementQueryError(w, e)
		return
	}
	events := []map[string]any{}
	rows, eventErr := a.db.QueryContext(r.Context(), `SELECT event_type,COALESCE(old_value::text,'null'),COALESCE(new_value::text,'null'),occurred_at FROM device_discovery_events WHERE device_id=$1::uuid ORDER BY occurred_at DESC,id DESC LIMIT 20`, id)
	if eventErr != nil {
		managementQueryError(w, eventErr)
		return
	}
	for rows.Next() {
		var eventType, oldJSON, newJSON string
		var occurred time.Time
		if rows.Scan(&eventType, &oldJSON, &newJSON, &occurred) == nil {
			var oldValue, newValue any
			_ = json.Unmarshal([]byte(oldJSON), &oldValue)
			_ = json.Unmarshal([]byte(newJSON), &newValue)
			events = append(events, map[string]any{"type": eventType, "oldValue": oldValue, "newValue": newValue, "occurredAt": occurred})
		}
	}
	rows.Close()
	services := []map[string]any{}
	serviceRows, serviceErr := a.db.QueryContext(r.Context(), `SELECT service_kind,protocol,port,status,first_seen_at,last_seen_at FROM device_discovered_services WHERE device_id=$1::uuid ORDER BY CASE service_kind WHEN 'web' THEN 0 ELSE 1 END,port,protocol`, id)
	if serviceErr != nil {
		managementQueryError(w, serviceErr)
		return
	}
	for serviceRows.Next() {
		var kind, serviceProtocol, serviceStatus string
		var port int
		var serviceFirstSeen, serviceLastSeen time.Time
		if serviceRows.Scan(&kind, &serviceProtocol, &port, &serviceStatus, &serviceFirstSeen, &serviceLastSeen) == nil {
			services = append(services, map[string]any{"kind": kind, "protocol": serviceProtocol, "port": port, "status": serviceStatus, "firstSeenAt": serviceFirstSeen, "lastSeenAt": serviceLastSeen})
		}
	}
	serviceRows.Close()
	v = map[string]any{"id": id, "name": name, "type": typ, "mac": mac, "currentIp": ip, "lastIp": lastIP, "ipMode": ipMode, "manufacturer": manufacturer, "model": model, "notes": notes, "webProtocol": proto, "webPort": wp, "sshPort": sp, "webEnabled": webEnabled, "sshEnabled": sshEnabled, "status": status, "isFixed": fixed, "firstSeenAt": firstSeen, "lastSeenAt": seen, "gatewayId": gid, "httpTitle": title, "httpServer": server, "redirectLocation": location, "sshBanner": banner, "httpsCertSubject": subject, "discoveryEvents": events, "discoveredServices": services}
	jsonOut(w, v)
}

type deviceMetadataRequest struct {
	Name         *string `json:"name"`
	Type         *string `json:"type"`
	IPMode       *string `json:"ipMode"`
	Manufacturer *string `json:"manufacturer"`
	Model        *string `json:"model"`
	Notes        *string `json:"notes"`
}

func validDeviceMetadata(value string, max int) bool {
	return len(value) <= max && strings.IndexFunc(value, unicode.IsControl) < 0
}

func (a *app) updateDeviceMetadata(w http.ResponseWriter, r *http.Request, id string) {
	if !a.requireAdmin(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	var req deviceMetadataRequest
	if !decodeManagementJSON(w, r, &req) {
		return
	}
	var name, typ, ipMode, manufacturer, model, notes string
	err := a.db.QueryRowContext(r.Context(), `SELECT COALESCE(name,''),COALESCE(type,''),ip_mode,COALESCE(manufacturer,''),COALESCE(model,''),COALESCE(notes,'') FROM devices WHERE id=$1::uuid`, id).Scan(&name, &typ, &ipMode, &manufacturer, &model, &notes)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "device unavailable", http.StatusServiceUnavailable)
		return
	}
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
	}
	if req.Type != nil {
		typ = strings.TrimSpace(*req.Type)
	}
	if req.Manufacturer != nil {
		manufacturer = strings.TrimSpace(*req.Manufacturer)
	}
	if req.Model != nil {
		model = strings.TrimSpace(*req.Model)
	}
	if req.Notes != nil {
		notes = strings.TrimSpace(*req.Notes)
	}
	if req.IPMode != nil {
		ipMode = strings.TrimSpace(*req.IPMode)
	}
	if !validDeviceMetadata(name, 160) || !validDeviceMetadata(typ, 160) || !validDeviceMetadata(manufacturer, 160) || !validDeviceMetadata(model, 160) || !validDeviceMetadata(notes, 8000) || (ipMode != "dhcp" && ipMode != "static") {
		http.Error(w, "invalid device metadata", http.StatusBadRequest)
		return
	}
	if _, err := a.db.ExecContext(r.Context(), `UPDATE devices SET name=$2,type=$3,ip_mode=$4,manufacturer=$5,model=$6,notes=$7 WHERE id=$1::uuid`, id, name, typ, ipMode, manufacturer, model, notes); err != nil {
		http.Error(w, "device update failed", http.StatusServiceUnavailable)
		return
	}
	p := principal(r)
	_, _ = a.db.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT NULLIF($2,'')::uuid,c.school_id,g.canteen_id,g.id,d.current_ip,COALESCE(d.web_port,d.ssh_port,0),'device_metadata_updated','device_metadata_update','success',now(),now()
		FROM devices d JOIN gateways g ON g.id=d.gateway_id JOIN canteens c ON c.id=g.canteen_id WHERE d.id=$1::uuid`, id, p.UserID)
	jsonOut(w, map[string]any{"id": id, "name": name, "type": typ, "ipMode": ipMode, "manufacturer": manufacturer, "model": model, "notes": notes})
}

// fixDevice promotes an existing discovery record into the administrator's
// fixed device ledger. It deliberately changes no endpoint, credentials,
// permissions, or scan history; repeating it is safe.
func (a *app) fixDevice(w http.ResponseWriter, r *http.Request, id string) {
	if !a.requireAdmin(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		http.Error(w, "设备名称不能为空", http.StatusBadRequest)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !validDeviceMetadata(req.Name, 160) || req.Name == "" {
		http.Error(w, "设备名称不能为空", http.StatusBadRequest)
		return
	}
	var changed bool
	err := a.db.QueryRowContext(r.Context(), `UPDATE devices d SET is_fixed=true,name=$2,
		web_protocol=CASE WHEN d.web_settings_manual THEN d.web_protocol ELSE (SELECT s.protocol FROM device_discovered_services s WHERE s.device_id=d.id AND s.service_kind='web' AND s.status='online' ORDER BY s.last_seen_at DESC,s.port LIMIT 1) END,
		web_port=CASE WHEN d.web_settings_manual THEN d.web_port ELSE (SELECT s.port FROM device_discovered_services s WHERE s.device_id=d.id AND s.service_kind='web' AND s.status='online' ORDER BY s.last_seen_at DESC,s.port LIMIT 1) END,
		web_enabled=CASE WHEN d.web_settings_manual THEN d.web_enabled ELSE EXISTS(SELECT 1 FROM device_discovered_services s WHERE s.device_id=d.id AND s.service_kind='web' AND s.status='online') END,
		ssh_port=CASE WHEN d.ssh_settings_manual THEN d.ssh_port ELSE (SELECT s.port FROM device_discovered_services s WHERE s.device_id=d.id AND s.service_kind='ssh' AND s.status='online' ORDER BY s.last_seen_at DESC,s.port LIMIT 1) END,
		ssh_enabled=CASE WHEN d.ssh_settings_manual THEN d.ssh_enabled ELSE EXISTS(SELECT 1 FROM device_discovered_services s WHERE s.device_id=d.id AND s.service_kind='ssh' AND s.status='online') END
		WHERE d.id=$1::uuid AND d.is_fixed=false RETURNING true`, id, strings.TrimSpace(req.Name)).Scan(&changed)
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if e := a.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM devices WHERE id=$1::uuid)`, id).Scan(&exists); e != nil || !exists {
			http.NotFound(w, r)
			return
		}
		jsonOut(w, map[string]any{"id": id, "isFixed": true, "changed": false})
		return
	}
	if err != nil {
		http.Error(w, "device update failed", http.StatusServiceUnavailable)
		return
	}
	p := principal(r)
	_, _ = a.db.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT NULLIF($2,'')::uuid,c.school_id,g.canteen_id,g.id,d.current_ip,COALESCE(d.web_port,d.ssh_port,0),'device_fixed','device_fixed_add','success',now(),now()
		FROM devices d JOIN gateways g ON g.id=d.gateway_id JOIN canteens c ON c.id=g.canteen_id WHERE d.id=$1::uuid`, id, p.UserID)
	jsonOut(w, map[string]any{"id": id, "isFixed": true, "changed": changed})
}

// unfixDevice removes a device from the fixed ledger without deleting its
// discovery record, service configuration, permissions, or SSH settings.
func (a *app) unfixDevice(w http.ResponseWriter, r *http.Request, id string) {
	if !a.requireAdmin(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	var changed bool
	err := a.db.QueryRowContext(r.Context(), `UPDATE devices SET is_fixed=false WHERE id=$1::uuid AND is_fixed=true RETURNING true`, id).Scan(&changed)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "移出固定设备失败", http.StatusServiceUnavailable)
		return
	}
	p := principal(r)
	_, _ = a.db.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT NULLIF($2,'')::uuid,c.school_id,g.canteen_id,g.id,d.current_ip,COALESCE(d.web_port,d.ssh_port,0),'device_unfixed','device_fixed_remove','success',now(),now()
		FROM devices d JOIN gateways g ON g.id=d.gateway_id JOIN canteens c ON c.id=g.canteen_id WHERE d.id=$1::uuid`, id, p.UserID)
	jsonOut(w, map[string]any{"id": id, "isFixed": false, "changed": changed})
}

func (a *app) renameFixedDevice(w http.ResponseWriter, r *http.Request, id string) {
	if !a.requireAdmin(w, r) {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		http.Error(w, "设备名称不能为空", http.StatusBadRequest)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || !validDeviceMetadata(req.Name, 160) {
		http.Error(w, "设备名称无效", http.StatusBadRequest)
		return
	}
	result, err := a.db.ExecContext(r.Context(), `UPDATE devices SET name=$2 WHERE id=$1::uuid AND is_fixed=true`, id, req.Name)
	if err != nil {
		http.Error(w, "更新设备名称失败", http.StatusServiceUnavailable)
		return
	}
	if n, _ := result.RowsAffected(); n == 0 {
		http.NotFound(w, r)
		return
	}
	jsonOut(w, map[string]any{"id": id, "name": req.Name})
}
