package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
)

// Only expose destinations from a verified policy, never another user's grants.
type clientConnection struct {
	Gateway string     `json:"gatewayId"`
	Address string     `json:"address,omitempty"`
	Site    int        `json:"site,omitempty"`
	Network string     `json:"network,omitempty"`
	Port    int        `json:"port"`
	UDP     bool       `json:"udp,omitempty"`
	Expires *time.Time `json:"expiresAt,omitempty"`
}

type headscaleClientRecord struct {
	machineKey           string
	ownerActive          bool
	OwnerActive          bool               `json:"ownerActive"`
	Subnets              []clientSubnet     `json:"subnets,omitempty"`
	Connections          []clientConnection `json:"connections"`
	ConnectionsAvailable bool               `json:"connectionsAvailable"`
	ID                   string             `json:"id"`
	Username             string             `json:"username"`
	Name                 string             `json:"name"`
	System               bool               `json:"system"`
	NodeID               string             `json:"nodeId,omitempty"`
	State                string             `json:"state"`
	Created              time.Time          `json:"createdAt"`
	Expires              *time.Time         `json:"expiresAt,omitempty"`
}

type headscaleClientConfig struct {
	origin, apiKey string
}

func loadHeadscaleClientConfig() (headscaleClientConfig, error) {
	origin := strings.TrimSuffix(strings.TrimSpace(os.Getenv("HEADSCALE_URL")), "/")
	_, err := headscaleNodeURL(origin)
	key := strings.TrimSpace(os.Getenv("HEADSCALE_API_KEY"))
	if err != nil {
		return headscaleClientConfig{}, errors.New("Headscale is not configured")
	}
	if strings.ContainsAny(key, " \t\r\n") {
		key = ""
	}
	return headscaleClientConfig{origin, key}, nil
}

func (a *app) adminHeadscaleClients(w http.ResponseWriter, r *http.Request) {
	a.headscaleClients(w, r, true)
}

func (a *app) myHeadscaleClients(w http.ResponseWriter, r *http.Request) {
	a.headscaleClients(w, r, false)
}

func (a *app) headscaleClients(w http.ResponseWriter, r *http.Request, admin bool) {
	w.Header().Set("Cache-Control", "no-store")
	if admin {
		if !a.requireAdmin(w, r) {
			return
		}
	} else if !a.auth(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "client registration unavailable", http.StatusServiceUnavailable)
		return
	}
	cfg, err := loadHeadscaleClientConfig()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	actor := principal(r).UserID
	switch r.Method {
	case http.MethodGet:
		a.listHeadscaleClients(w, r, cfg, actor, admin)
	case http.MethodPost:
		a.updateHeadscaleClient(w, r, cfg, actor, admin)
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (a *app) listHeadscaleClients(w http.ResponseWriter, r *http.Request, cfg headscaleClientConfig, actor string, admin bool) {
	rows, err := a.db.QueryContext(r.Context(), `SELECT e.id::text,u.username,COALESCE(e.node_id,''),COALESCE(e.application_state,CASE
        WHEN e.revoked_at IS NOT NULL THEN 'revoked'
        WHEN e.node_id IS NOT NULL THEN 'registered'
        WHEN e.preauth_key_id IS NOT NULL THEN 'issued'
        ELSE 'pending' END),e.created_at,e.preauth_expires_at,e.device_name,
        COALESCE(e.node_id=$4 AND $4<>'',false), COALESCE(e.machine_key,''), NOT u.disabled AND u.deleted_at IS NULL
        FROM headscale_client_enrollments e JOIN users u ON u.id=e.user_id
        WHERE e.origin=$1 AND ($3 OR (e.user_id::text=$2 AND ($4='' OR COALESCE(e.node_id,'')<>$4)))
        ORDER BY e.created_at DESC, e.id DESC`, cfg.origin, actor, admin, strings.TrimSpace(os.Getenv("HEADSCALE_BROWSER_NODE_ID")))
	if err != nil {
		http.Error(w, "cannot read client registrations", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	clients := make([]headscaleClientRecord, 0)
	for rows.Next() {
		var client headscaleClientRecord
		if err := rows.Scan(&client.ID, &client.Username, &client.NodeID, &client.State, &client.Created, &client.Expires, &client.Name, &client.System, &client.machineKey, &client.ownerActive); err != nil {
			http.Error(w, "cannot read client registrations", http.StatusInternalServerError)
			return
		}
		clients = append(clients, client)
		clients[len(clients)-1].OwnerActive = client.ownerActive
	}
	if rows.Err() != nil {
		http.Error(w, "cannot read client registrations", http.StatusInternalServerError)
		return
	}
	routeError := false
	verifiedClients := make(map[string]bool)
	if admin {
		nodes, e := cfg.routeNodes(r.Context())
		routeError = e != nil
		if e == nil {
			resolve := verifiedHeadscaleNodeAddresses(nodes)
			identities := make(map[string]string, len(nodes))
			for _, n := range nodes {
				identities[n.ID] = n.MachineKey
			}
			for i, c := range clients {
				if !c.System && c.State == "revoked" && c.NodeID != "" && c.machineKey != "" && identities[c.NodeID] == c.machineKey {
					clients[i].State = "cleanup_required"
				}
				if !c.System && c.State == "registered" {
					verifiedClients[c.ID] = c.ownerActive && resolve(c.NodeID, c.machineKey).IsValid()
					clients[i].Subnets = clientSubnets(nodes, c.NodeID, c.machineKey, c.ownerActive, resolve)
				}
			}
		}
	}
	a.mu.RLock()
	snapshot := a.headscaleAccessSnapshot
	a.mu.RUnlock()
	if snapshot != nil && time.Since(snapshot.verifiedAt) <= 45*time.Second {
		for i, c := range clients {
			if c.System || c.State != "registered" {
				continue
			}
			clients[i].ConnectionsAvailable = true
			clients[i].Connections = make([]clientConnection, 0)
			for _, dest := range snapshot.connections[c.ID] {
				if dest.Expires == nil || time.Now().Before(*dest.Expires) {
					clients[i].Connections = append(clients[i].Connections, dest)
				}
			}
		}
	}
	var effectiveScopes []headscalePolicyGrant
	if admin && !routeError {
		// Use the same enabled-account and registered-node selection as policy generation.
		effectiveScopes, err = a.clientScopes(r.Context(), cfg.origin)
		if err != nil {
			effectiveScopes = nil
		} else {
			filtered := make([]headscalePolicyGrant, 0, len(effectiveScopes))
			for _, scope := range effectiveScopes {
				if verifiedClients[scope.ClientID] && (scope.ProviderID == "" || verifiedClients[scope.ProviderID]) {
					filtered = append(filtered, scope.effectiveRouteScope())
				}
			}
			effectiveScopes = filtered
		}
	}
	jsonOut(w, map[string]any{"clients": clients, "headscaleUrl": cfg.origin, "routeError": routeError, "effectiveScopes": effectiveScopes})
}

func (a *app) updateHeadscaleClient(w http.ResponseWriter, r *http.Request, cfg headscaleClientConfig, actor string, admin bool) {
	var in struct {
		Prefix string `json:"prefix"`
		AuthID string `json:"authId"`
		Action string `json:"action"`
		ID     string `json:"id"`
		Name   string `json:"name"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != "application/json" ||
		dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid registration request", http.StatusBadRequest)
		return
	}
	if admin && (in.Action == "approveRoute" || in.Action == "disableRoute") {
		a.updateClientSubnet(w, r, cfg, actor, in.ID, in.Prefix, in.Action == "approveRoute")
		return
	}
	a.handleHeadscaleApplication(w, r, cfg, actor, admin, in.Action, in.ID, in.AuthID, in.Name)
}

var (
	errHeadscaleClientConflict    = errors.New("Headscale client registration conflict")
	errHeadscaleClientUnavailable = errors.New("Headscale client service unavailable")
)

// Accept an Auth ID or a registration URL belonging to this Headscale origin.
func headscaleApplicationAuthID(raw, origin string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		base, baseErr := url.Parse(origin)
		if err != nil || baseErr != nil || u.Scheme != base.Scheme || !strings.EqualFold(u.Host, base.Host) ||
			u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(u.Path, "/register/") {
			return "", false
		}
		raw = strings.TrimSuffix(strings.TrimPrefix(u.Path, "/register/"), "/")
	}
	if raw == "" || len(raw) > 256 || strings.ContainsAny(raw, " /?#%\\\r\n\t") {
		return "", false
	}
	return raw, true
}

func (a *app) handleHeadscaleApplication(w http.ResponseWriter, r *http.Request, cfg headscaleClientConfig, actor string, admin bool, action, id, rawAuth, name string) {
	allowed := (!admin && (action == "apply" || action == "cancel")) ||
		(admin && (action == "approve" || action == "reject" || action == "revoke"))
	if !allowed {
		http.Error(w, "无权执行此登记操作", http.StatusForbidden)
		return
	}
	var encrypted []byte
	var hash string
	if action == "apply" {
		authID, ok := headscaleApplicationAuthID(rawAuth, cfg.origin)
		name = strings.TrimSpace(name)
		if !ok || utf8.RuneCountInString(name) > 100 {
			http.Error(w, "授权码或设备名称无效", http.StatusBadRequest)
			return
		}
		if a.sshCipher == nil {
			http.Error(w, "登记加密服务不可用", http.StatusServiceUnavailable)
			return
		}
		var err error
		encrypted, err = a.sshCipher.seal(authID)
		if err != nil {
			http.Error(w, "登记加密服务不可用", http.StatusServiceUnavailable)
			return
		}
		sum := sha256.Sum256([]byte(authID))
		hash = hex.EncodeToString(sum[:])
	} else {
		var uuid pgtype.UUID
		if uuid.Scan(id) != nil || !uuid.Valid {
			http.Error(w, "登记记录编号无效", http.StatusBadRequest)
			return
		}
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		http.Error(w, "无法更新客户端登记", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback()
	var owner string
	if action == "apply" {
		owner = actor
		// Serialize submissions for the same Auth ID across application instances.
		_, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", cfg.origin+":"+hash)
		if err == nil {
			var exists bool
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM headscale_client_enrollments
				WHERE origin=$1 AND auth_hash=$2 AND application_state='pending')`, cfg.origin, hash).Scan(&exists)
			if err == nil && exists {
				http.Error(w, "此授权码已有待审批申请", http.StatusConflict)
				return
			}
		}
		if err == nil {
			err = tx.QueryRowContext(ctx, `INSERT INTO headscale_client_enrollments(origin,user_id,device_name,application_state,auth_cipher,auth_hash)
				VALUES($1,$2::uuid,$3,'pending',$4,$5) RETURNING id::text`, cfg.origin, actor, name, encrypted, hash).Scan(&id)
		}
	} else {
		var state, node, machine string
		var secret []byte
		err = tx.QueryRowContext(ctx, `SELECT user_id::text,COALESCE(application_state,CASE WHEN revoked_at IS NOT NULL THEN 'revoked'
			WHEN node_id IS NOT NULL THEN 'registered' ELSE 'pending' END),COALESCE(node_id,''),COALESCE(machine_key,''),auth_cipher
			FROM headscale_client_enrollments WHERE id=$1::uuid AND origin=$2 AND ($3 OR user_id::text=$4) FOR UPDATE`,
			id, cfg.origin, admin, actor).Scan(&owner, &state, &node, &machine, &secret)
		if err == nil {
			browser := strings.TrimSpace(os.Getenv("HEADSCALE_BROWSER_NODE_ID"))
			if browser != "" && node == browser {
				http.Error(w, "系统管理节点受保护", http.StatusForbidden)
				return
			}
			if (action == "revoke" && (node == "" || (state != "registered" && state != "revoked"))) || (action != "revoke" && state != "pending") {
				http.Error(w, "当前登记状态不允许此操作", http.StatusConflict)
				return
			}
			switch action {
			case "revoke":
				var bound bool
				err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM gateway_headscale_nodes
					WHERE origin=$1 AND (node_id=$2 OR machine_key=$3 OR issuer_machine_key=$3))`, cfg.origin, node, machine).Scan(&bound)
				if err != nil || bound {
					http.Error(w, "无法排除网关绑定，未删除节点", http.StatusConflict)
					return
				}
				if err = cfg.deleteBoundHeadscaleNode(ctx, node, machine); err != nil {
					http.Error(w, "未确认 Headscale 节点已删除，登记状态未变，请核对节点后重试", http.StatusBadGateway)
					return
				}
				for _, query := range []string{
					"DELETE FROM headscale_client_gateway_grants WHERE client_id=$1",
					"DELETE FROM headscale_device_grants WHERE client_id=$1",
				} {
					if _, err = tx.ExecContext(ctx, query, id); err != nil {
						break
					}
				}
			case "cancel", "reject":
				if len(secret) != 0 {
					if a.sshCipher == nil {
						err = errHeadscaleClientUnavailable
						break
					}
					var authID string
					authID, err = a.sshCipher.open(secret)
					if err == nil {
						err = cfg.request(ctx, "auth/reject", map[string]string{"authId": authID}, &struct{}{})
					}
				}
			case "approve":
				var enabled bool
				if e := tx.QueryRowContext(ctx, "SELECT NOT disabled AND deleted_at IS NULL FROM users WHERE id=$1::uuid FOR SHARE", owner).Scan(&enabled); e != nil || !enabled {
					http.Error(w, "申请账号不可用，无法批准入网", http.StatusConflict)
					return
				}
				var authID string
				if a.sshCipher == nil {
					err = errHeadscaleClientUnavailable
				} else {
					authID, err = a.sshCipher.open(secret)
				}
				if err == nil {
					err = a.registerHeadscaleClient(ctx, tx, cfg, id, authID)
				}
				if err == nil && browser != "" {
					var registeredNode string
					err = tx.QueryRowContext(ctx, "SELECT node_id FROM headscale_client_enrollments WHERE id=$1::uuid", id).Scan(&registeredNode)
					if err == nil && registeredNode == browser {
						err = errHeadscaleClientConflict
					}
				}
			}
			if err == nil {
				newState := map[string]string{"approve": "registered", "reject": "rejected", "cancel": "cancelled", "revoke": "revoked"}[action]
				_, err = tx.ExecContext(ctx, `UPDATE headscale_client_enrollments SET application_state=$2,
					node_id=CASE WHEN $2='revoked' THEN NULL ELSE node_id END,
					machine_key=CASE WHEN $2='revoked' THEN NULL ELSE machine_key END,
					gateway_scope=CASE WHEN $2='revoked' THEN '' ELSE gateway_scope END,
					auth_cipher=NULL,auth_hash=NULL,decided_at=now(),revoked_at=CASE WHEN $2='revoked' THEN COALESCE(revoked_at,now()) ELSE revoked_at END
					WHERE id=$1::uuid`, id, newState)
			}
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "登记记录不存在", http.StatusNotFound)
		return
	}
	if errors.Is(err, errHeadscaleClientConflict) {
		http.Error(w, "授权码已失效或节点身份不匹配，请核对客户端登录请求。", http.StatusConflict)
		return
	}
	if errors.Is(err, errHeadscaleClientUnavailable) {
		http.Error(w, "Headscale 登记服务或策略暂不可用", http.StatusServiceUnavailable)
		return
	}
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(user_id,target_user_id,action,outcome,result,started_at,ended_at)
			VALUES($1::uuid,$2::uuid,$3,'success',$4,now(),now())`, actor, owner, "headscale_client_"+action, "registration="+id)
	}
	if err != nil || tx.Commit() != nil {
		http.Error(w, "无法更新客户端登记", http.StatusInternalServerError)
		return
	}
	result := map[string]any{"id": id}
	if action == "revoke" || action == "approve" {
		syncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), headscalePolicySyncTimeout)
		defer cancel()
		if headscaleClientPolicyEnabled() {
			_, err = a.syncHeadscaleClientPolicy(syncCtx)
		} else {
			err = verifyHeadscaleEnrollmentPolicy(syncCtx, cfg.origin, cfg.apiKey, strings.TrimSpace(os.Getenv("HEADSCALE_ENROLL_POLICY_SHA256")))
		}
		result["policySynced"] = err == nil
	}
	jsonOut(w, result)
}

func (cfg headscaleClientConfig) request(ctx context.Context, path string, input, output any) error {
	method := http.MethodGet
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, cfg.origin+"/api/v1/"+path, body)
	if err != nil {
		return errHeadscaleClientUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+cfg.apiKey)
	req.Header.Set("Content-Type", "application/json")
	var resp *http.Response
	routeWrite := strings.HasSuffix(path, "/approve_routes") && method == http.MethodPost
	if routeWrite {
		resp, err = headscaleHTTPDoWithTimeout(req, headscaleRouteWriteTimeout)
	} else {
		resp, err = headscaleHTTPClient.Do(req)
	}
	if err != nil {
		if routeWrite && headscaleRequestTimedOut(err) {
			return err
		}
		return errHeadscaleClientUnavailable
	}
	defer resp.Body.Close()
	if path == "auth/reject" && resp.StatusCode == http.StatusNotFound {
		var status struct{ Code int }
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&status) == nil && status.Code == 5 {
			return nil // gRPC NotFound: the pending authentication has already expired.
		}
		return errHeadscaleClientUnavailable
	}
	if method == http.MethodPost && (resp.StatusCode == 400 || resp.StatusCode == 404) {
		return errHeadscaleClientConflict
	}
	if resp.StatusCode != 200 {
		return errHeadscaleClientUnavailable
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(output); err != nil {
		if routeWrite && headscaleRequestTimedOut(err) {
			return err
		}
		return errHeadscaleClientUnavailable
	}
	return nil
}

// AuthRegister takes a name. Resolve the configured numeric identity before approval.
func (cfg headscaleClientConfig) approve(ctx context.Context, user, authID string) (headscaleNodeDetails, error) {
	var result struct{ Node headscaleNodeDetails }
	var list struct{ Users []struct{ ID, Name string } }
	if cfg.request(ctx, "user?id="+user, nil, &list) != nil || len(list.Users) != 1 || list.Users[0].ID != user || list.Users[0].Name == "" {
		return result.Node, errHeadscaleClientUnavailable
	}
	err := cfg.request(ctx, "auth/register", map[string]string{"user": list.Users[0].Name, "authId": authID}, &result)
	if err != nil {
		return result.Node, err
	}
	n := result.Node
	if n.User.ID != user || n.ID == "" || n.MachineKey == "" || n.NodeKey == "" {
		return n, errHeadscaleClientConflict
	}
	return n, nil
}

func (a *app) registerHeadscaleClient(ctx context.Context, tx *sql.Tx, cfg headscaleClientConfig, id, authID string) error {
	user, err := strconv.ParseUint(strings.TrimSpace(os.Getenv("HEADSCALE_CLIENT_USER_ID")), 10, 64)
	gateway, _ := strconv.ParseUint(strings.TrimSpace(os.Getenv("HEADSCALE_ENROLL_USER_ID")), 10, 64)
	if err != nil || user == 0 || user == gateway || cfg.apiKey == "" || a.verifyManagedHeadscalePolicy(ctx, cfg.origin, cfg.apiKey) != nil {
		return errHeadscaleClientUnavailable
	}
	node, err := cfg.approve(ctx, strconv.FormatUint(user, 10), authID)
	if err != nil {
		return err
	}
	// Before native deletion was implemented, revoked registrations kept the
	// unique identity even after the node was independently removed.
	if _, err = tx.ExecContext(ctx, `UPDATE headscale_client_enrollments SET node_id=NULL,machine_key=NULL
 WHERE origin=$1 AND revoked_at IS NOT NULL AND machine_key=$2 AND node_id<>$3
 AND node_id<>$4`, cfg.origin, node.MachineKey, node.ID, strings.TrimSpace(os.Getenv("HEADSCALE_BROWSER_NODE_ID"))); err != nil {
		return err
	}
	update, err := tx.ExecContext(ctx, `UPDATE headscale_client_enrollments SET node_id=$2,machine_key=$3
        WHERE id=$1::uuid AND NOT EXISTS (SELECT 1 FROM gateway_headscale_nodes g
        WHERE g.origin=$4 AND (g.node_id=$2 OR g.machine_key=$3))`,
		id, node.ID, node.MachineKey, cfg.origin)
	if err != nil {
		return err
	}
	count, err := update.RowsAffected()
	if err == nil && count != 1 {
		return errHeadscaleClientConflict
	}
	return err
}
