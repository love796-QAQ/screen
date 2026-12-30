package main

import (
	"context"
	"log"
	"net/http"
	"time"
)

const shareNames = ` FROM device_shares d LEFT JOIN gateways g ON d.gateway=g.gateway_id LEFT JOIN headscale_client_enrollments c ON d.client_id=c.id `
const shareName = `COALESCE(NULLIF(c.device_name,''),NULLIF(g.name,''),NULLIF(g.hostname,''),d.gateway,d.target)`

func (h *shareHub) shareEvent(id, actor, action string, failed bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	outcome := "success"
	if failed {
		outcome = "failure"
	}
	_, err := h.a.db.ExecContext(ctx, `INSERT INTO audit_logs(user_id,action,outcome,result,session_type,target_host,started_at,ended_at)
 SELECT NULLIF($1,'')::uuid,$2,$3,d.id,'device_share',NULLIF(d.target,'gateway')::inet,now(),now() FROM device_shares d WHERE d.id=$4`, actor, action, outcome, id)
	if err != nil {
		log.Printf("share audit %s: %v", action, err)
	}
}

func (h *shareHub) overview(w http.ResponseWriter, ctx context.Context) {
	items := []map[string]any{}
	events := []map[string]any{}
	fail := func() { managementError(w, "无法读取设备分享", 500) }
	rows, err := h.a.db.QueryContext(ctx, `SELECT d.id,`+shareName+`,COALESCE(d.client_id::text,''),COALESCE(d.gateway,''),d.target,d.web_port,d.ssh_port,d.created_at,d.expires_at,d.note,COALESCE((SELECT username FROM users WHERE users.id=d.owner_id),''),(SELECT max(created_at) FROM audit_logs a WHERE a.session_type='device_share' AND a.result=d.id AND a.action IN ('share_web','share_ssh'))`+shareNames+` WHERE d.revoked_at IS NULL AND (d.expires_at IS NULL OR d.expires_at>now()) ORDER BY d.created_at DESC`)
	if err != nil {
		fail()
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, name, client, gateway, target, note, creator string
		var web, ssh int
		var created time.Time
		var expires, last *time.Time
		if rows.Scan(&id, &name, &client, &gateway, &target, &web, &ssh, &created, &expires, &note, &creator, &last) != nil {
			fail()
			return
		}
		items = append(items, map[string]any{"id": id, "name": name, "client": client, "gateway": gateway, "target": target, "webPort": web, "sshPort": ssh, "created": created, "expires": expires, "lastUsed": last, "note": note, "creator": creator, "activeConnections": h.connectionCount(id)})
	}
	if rows.Err() != nil {
		fail()
		return
	}
	labels := map[string]string{"share_expiry": "修改有效期", "share_created": "创建分享", "share_revoked": "撤销分享", "share_ssh": "SSH 已连接", "share_web": "Web 已验证", "share_auth_failed": "凭据验证失败", "share_offline": "组网尚未就绪", "share_unavailable": "目标连接失败", "share_timeout": "目标连接超时", "share_denied": "目标超出分享范围"}
	logs, err := h.a.db.QueryContext(ctx, `SELECT e.result,COALESCE(NULLIF(c.device_name,''),NULLIF(g.name,''),d.gateway,host(e.target_host),'已移除设备'),e.action,e.created_at FROM (SELECT result,target_host,action,created_at FROM audit_logs WHERE session_type='device_share' ORDER BY created_at DESC LIMIT 100) e LEFT JOIN device_shares d ON d.id=e.result LEFT JOIN gateways g ON d.gateway=g.gateway_id LEFT JOIN headscale_client_enrollments c ON d.client_id=c.id ORDER BY e.created_at DESC`)
	if err != nil {
		fail()
		return
	}
	defer logs.Close()
	for logs.Next() {
		var id, name, action string
		var at time.Time
		if logs.Scan(&id, &name, &action, &at) != nil {
			fail()
			return
		}
		events = append(events, map[string]any{"id": id, "name": name, "action": labels[action], "at": at})
	}
	if logs.Err() != nil {
		fail()
		return
	}
	jsonOut(w, map[string]any{"items": items, "events": events})
}

func (h *shareHub) changeExpiry(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID      string
		Minutes *int
	}
	if !decodeManagementJSON(w, r, &input) {
		return
	}
	if input.Minutes == nil {
		managementError(w, "请选择有效期", 400)
		return
	}
	var expiry *time.Time
	switch *input.Minutes {
	case 0:
	case 15, 60, 1440, 10080:
		t := time.Now().Add(time.Duration(*input.Minutes) * time.Minute)
		expiry = &t
	default:
		managementError(w, "有效期无效", 400)
		return
	}
	ctx := r.Context()
	s := h.credential(ctx, input.ID)
	if s == nil {
		managementError(w, "分享已失效", 409)
		return
	}
	if expiry == nil && s.Client == "" && s.Target != "gateway" {
		var fixed bool
		if h.a.db.QueryRowContext(ctx, shareFixedSQL, s.Gateway, s.Target).Scan(&fixed) != nil || !fixed {
			managementError(w, "长期分享仅限网关或固定设备", 409)
			return
		}
	}
	result, err := h.a.db.ExecContext(ctx, "UPDATE device_shares SET expires_at=$2 WHERE id=$1 AND "+liveShare, s.ID, expiry)
	if err != nil {
		managementError(w, "保存失败", 500)
		return
	}
	if n, _ := result.RowsAffected(); n != 1 {
		managementError(w, "分享已失效", 409)
		return
	}
	h.shareEvent(s.ID, principal(r).UserID, "share_expiry", false)
	verified := true
	if s.Client != "" {
		syncCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), headscalePolicySyncTimeout)
		defer stop()
		_, err = h.a.syncHeadscaleClientPolicy(syncCtx)
		verified = err == nil
	}
	jsonOut(w, map[string]bool{"saved": true, "verified": verified})
}
