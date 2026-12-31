package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

func validHeadscaleBinding(nodeID, machineKey string) bool {
	id, err := strconv.ParseUint(nodeID, 10, 64)
	return err == nil && id > 0 && strconv.FormatUint(id, 10) == nodeID && strings.TrimSpace(machineKey) != "" &&
		nodeID != strings.TrimSpace(os.Getenv("HEADSCALE_BROWSER_NODE_ID"))
}

// A missing binding is safe to retry. A reused ID or machine key is not.
func matchHeadscaleBinding(nodes []headscaleNodeDetails, nodeID, machineKey string) (*headscaleNodeDetails, error) {
	var found *headscaleNodeDetails
	for i := range nodes {
		n := &nodes[i]
		if n.ID != nodeID && n.MachineKey != machineKey {
			continue
		}
		if found != nil || n.ID != nodeID || n.MachineKey != machineKey {
			return nil, errHeadscaleClientConflict
		}
		found = n
	}
	return found, nil
}

func (cfg headscaleClientConfig) deleteBoundHeadscaleNode(ctx context.Context, nodeID, machineKey string) error {
	if cfg.apiKey == "" || !validHeadscaleBinding(nodeID, machineKey) {
		return errHeadscaleClientConflict
	}
	nodes, err := cfg.routeNodes(ctx)
	if err != nil {
		return errHeadscaleClientUnavailable
	}
	return cfg.deleteFromSnapshot(ctx, nodes, nodeID, machineKey)
}

// Use the same fresh snapshot for orphan eligibility and identity checks.
// A timeout cannot tell us whether DeleteNode committed, so always read back.
func (cfg headscaleClientConfig) deleteFromSnapshot(ctx context.Context, nodes []headscaleNodeDetails, nodeID, machineKey string) error {
	if cfg.apiKey == "" || !validHeadscaleBinding(nodeID, machineKey) {
		return errHeadscaleClientConflict
	}
	if n, err := matchHeadscaleBinding(nodes, nodeID, machineKey); err != nil || n == nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, cfg.origin+"/api/v1/node/"+nodeID, nil)
	if err != nil {
		return errHeadscaleClientUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+cfg.apiKey)
	resp, err := headscaleHTTPClient.Do(req)
	if err == nil {
		resp.Body.Close()
	}
	nodes, err = cfg.routeNodes(ctx)
	if err != nil {
		return errHeadscaleClientUnavailable
	}
	if n, err := matchHeadscaleBinding(nodes, nodeID, machineKey); err != nil || n != nil {
		return errHeadscaleClientUnavailable
	}
	return nil
}

// Include incomplete and recycled bindings. Never offer cleanup on lookup failure.
func (a *app) orphanTokens(ctx context.Context, origin string, nodes []headscaleNodeDetails) map[string]string {
	if a.db == nil {
		return nil
	}
	manager := strings.TrimSpace(os.Getenv("HEADSCALE_BROWSER_NODE_ID"))
	if manager == "" {
		return nil
	}
	refs, err := a.db.QueryContext(ctx, `SELECT node_id,machine_key,preauth_key_id,issuer_machine_key,recovery_node_id,recovery_source_key_id
 FROM gateway_headscale_nodes WHERE origin=$1 UNION ALL
 SELECT node_id,machine_key,preauth_key_id,NULL,NULL,NULL FROM headscale_client_enrollments WHERE origin=$1`, origin)
	if err != nil {
		return nil
	}
	defer refs.Close()
	ids, keys, auth := map[string]bool{manager: true}, map[string]bool{}, map[string]bool{}
	for refs.Next() {
		var id, key, pre, issuer, recovery, source *string
		if refs.Scan(&id, &key, &pre, &issuer, &recovery, &source) != nil {
			return nil
		}
		for _, v := range []*string{id, recovery} {
			if v != nil {
				ids[*v] = true
			}
		}
		for _, v := range []*string{key, issuer} {
			if v != nil {
				keys[*v] = true
			}
		}
		for _, v := range []*string{pre, source} {
			if v != nil && *v != "" {
				auth[*v] = true
			}
		}
	}
	if refs.Err() != nil {
		return nil
	}
	result := map[string]string{}
	for _, n := range nodes {
		if n.ID == "" || n.MachineKey == "" || n.Online || ids[n.ID] || keys[n.MachineKey] || auth[n.PreAuthKey.ID] {
			continue
		}
		if n.User.ID == "" || (n.User.ID != os.Getenv("HEADSCALE_CLIENT_USER_ID") && n.User.ID != os.Getenv("HEADSCALE_ENROLL_USER_ID")) {
			continue
		}
		created, err := time.Parse(time.RFC3339Nano, n.CreatedAt)
		if err != nil || created.IsZero() || time.Since(created) < 10*time.Minute {
			continue
		}
		result[n.ID] = fmt.Sprintf("%x", sha256.Sum256([]byte(origin+"|"+n.ID+"|"+n.MachineKey+"|"+n.CreatedAt)))
	}
	return result
}

func (a *app) deleteOrphanNode(w http.ResponseWriter, r *http.Request) {
	var in struct{ NodeID, OrphanToken string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&in) != nil || in.NodeID == "" || in.OrphanToken == "" {
		http.Error(w, "请刷新节点列表", 400)
		return
	}
	cfg, err := loadHeadscaleClientConfig()
	if err != nil {
		http.Error(w, "Headscale 未配置", 503)
		return
	}
	ctx := r.Context()
	nodes, err := cfg.routeNodes(ctx)
	if err != nil {
		http.Error(w, "无法读取节点", 502)
		return
	}
	if a.orphanTokens(ctx, cfg.origin, nodes)[in.NodeID] != in.OrphanToken {
		http.Error(w, "节点状态或关联已变更，未清理", 409)
		return
	}
	for _, n := range nodes {
		if n.ID != in.NodeID {
			continue
		}
		if err = cfg.deleteFromSnapshot(ctx, nodes, n.ID, n.MachineKey); err != nil {
			http.Error(w, "未确认节点已删除，请刷新核对", 502)
			return
		}
		a.wakeHeadscaleClientPolicy()
		// A disconnected browser must not cancel the audit of a completed delete.
		auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		actor := principal(r).UserID
		_, err = a.db.ExecContext(auditCtx, `INSERT INTO audit_logs(user_id,action,outcome,result,started_at,ended_at)
 VALUES($1::uuid,'headscale_orphan_delete','success',$2,now(),now())`, actor, "node="+n.ID)
		if err != nil {
			slog.Error("headscale_orphan_audit_failed", "node_id", n.ID, "actor_id", actor, "error", err)
			jsonOut(w, map[string]bool{"deleted": true, "auditWarning": true})
			return
		}
		jsonOut(w, map[string]bool{"deleted": true})
		return
	}
	http.Error(w, "节点已变更", 409)
}
