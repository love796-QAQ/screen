package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// Only delete an exact binding on the configured control plane. A timeout
// cannot tell us whether DeleteNode committed, so always read the result.
func (cfg headscaleClientConfig) deleteBoundHeadscaleNode(ctx context.Context, nodeID, machineKey string) error {
	id, err := strconv.ParseUint(nodeID, 10, 64)
	if err != nil || id == 0 || strconv.FormatUint(id, 10) != nodeID || strings.TrimSpace(machineKey) == "" ||
		nodeID == strings.TrimSpace(os.Getenv("HEADSCALE_BROWSER_NODE_ID")) || cfg.apiKey == "" {
		return errHeadscaleClientConflict
	}
	present := func() (bool, error) {
		nodes, err := cfg.routeNodes(ctx)
		if err != nil {
			return false, errHeadscaleClientUnavailable
		}
		found := false
		for _, n := range nodes {
			if n.ID != nodeID && n.MachineKey != machineKey {
				continue
			}
			if found || n.ID != nodeID || n.MachineKey != machineKey {
				return false, errHeadscaleClientConflict
			}
			found = true
		}
		return found, nil
	}
	if exists, err := present(); err != nil || !exists {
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
	if exists, err := present(); err != nil || exists {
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
		if err = cfg.deleteBoundHeadscaleNode(ctx, n.ID, n.MachineKey); err != nil {
			http.Error(w, "未确认节点已删除，请刷新核对", 502)
			return
		}
		_, err = a.db.ExecContext(ctx, `INSERT INTO audit_logs(user_id,action,outcome,result,started_at,ended_at)
 VALUES($1::uuid,'headscale_orphan_delete','success',$2,now(),now())`, principal(r).UserID, "node="+n.ID)
		if err != nil {
			http.Error(w, "节点已清理，审计记录写入失败", 500)
			return
		}
		a.wakeHeadscaleClientPolicy()
		jsonOut(w, map[string]bool{"deleted": true})
		return
	}
	http.Error(w, "节点已变更", 409)
}
