package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

var errGatewayTransferDenied = errors.New("only a platform administrator may move a physical registry between organizations")

type bindRequest struct {
	CanteenID       string   `json:"canteenId"`
	Name            string   `json:"name"`
	AllowedNetworks []string `json:"allowedNetworks"`
}

// gatewaySettingsRequest only permits a bound gateway to move within its
// current organization.  Cross-organization movement remains a bind
// lifecycle operation with its separate archival safeguards.
type gatewaySettingsRequest struct {
	OrganizationID  string   `json:"organizationId"`
	CanteenID       string   `json:"canteenId"`
	Name            string   `json:"name"`
	AllowedNetworks []string `json:"allowedNetworks"`
}

const gatewayNameMaxLength = 160

// Shared by the HTTP preflight and the locked assignment transaction.
const gatewayTargetOrgSQL = `SELECT c.school_id::text FROM canteens c JOIN schools s ON s.id=c.school_id
	WHERE c.id=$1::uuid AND s.deleted_at IS NULL AND s.suspended_at IS NULL AND ` + activeDepartmentSQL

type gatewayNameRequest struct {
	Name string `json:"name"`
}

func (a *app) bind(ctx context.Context, id string, r bindRequest) (*Gateway, error) {
	if r.CanteenID == "" {
		return nil, gatewayInputError("canteenId is required")
	}
	var err error
	if r.AllowedNetworks != nil {
		r.AllowedNetworks, err = normalizedAllowedNetworks(r.AllowedNetworks)
		if err != nil {
			return nil, err
		}
	}
	if r.Name, err = normalizedGatewayName(r.Name, id); err != nil {
		return nil, err
	}
	if a.db == nil {
		a.mu.Lock()
		g := a.memory[id]
		if g == nil {
			a.mu.Unlock()
			return nil, sql.ErrNoRows
		}
		g.CanteenID = &r.CanteenID
		g.Name = r.Name
		g.Status = "online"
		g.AllowedNetworks = append([]string(nil), r.AllowedNetworks...)
		cp := *g
		a.mu.Unlock()
		a.pushAck(id, &cp)
		return &cp, nil
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	tx, e := a.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if e = lockTenantStructure(ctx, tx); e != nil {
		return nil, e
	}
	actor, _ := ctx.Value(principalKey{}).(loginSession)
	var dbid, oldCanteen, oldSchool, targetSchool string
	if e = tx.QueryRowContext(ctx, `SELECT g.id::text,COALESCE(g.canteen_id::text,''),COALESCE(c.school_id::text,'') FROM gateways g LEFT JOIN canteens c ON c.id=g.canteen_id WHERE g.gateway_id=$1 AND g.gateway_id NOT LIKE '%#archived#%' FOR UPDATE OF g`, id).Scan(&dbid, &oldCanteen, &oldSchool); e != nil {
		return nil, e
	}
	// Explicit unbind clears the department but retains the business data.
	// Older installations recorded the former owner only in the audit log.
	if oldCanteen == "" {
		if e = tx.QueryRowContext(ctx, `SELECT COALESCE(
			(SELECT school_id::text FROM gateway_assignment_history WHERE gateway_id=$1 ORDER BY id DESC LIMIT 1),
			(SELECT school_id::text FROM audit_logs WHERE gateway_id=$1 AND action='gateway_unbind' AND outcome='success' ORDER BY id DESC LIMIT 1),'')`, dbid).Scan(&oldSchool); e != nil {
			return nil, e
		}
	}
	// FOR SHARE keeps the target department stable through the assignment. The
	// shared tenant structure lock above also covers the recursive delete path.
	if e = tx.QueryRowContext(ctx, gatewayTargetOrgSQL+` FOR SHARE OF c`, r.CanteenID).Scan(&targetSchool); e != nil {
		return nil, gatewayInputError("target department is unavailable")
	}
	// A gateway row owns devices, SSH settings, and audit relationships. Moving
	// that row across organizations would expose all of those objects. Archive
	// the old *business* row under a generation-qualified logical id and create
	// a clean row for the same authenticated physical registry instead.
	transfer := oldSchool != "" && oldSchool != targetSchool
	if transfer {
		var platform bool
		if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id::text=$1 AND platform_admin AND NOT disabled AND deleted_at IS NULL)`, actor.UserID).Scan(&platform); e != nil {
			return nil, e
		}
		if !platform {
			return nil, errGatewayTransferDenied
		}
	}
	closed, e := revokeSessions(ctx, tx, "", actor.UserID, true, dbid)
	if e != nil {
		return nil, e
	}
	if transfer {
		if _, e = tx.ExecContext(ctx, `UPDATE device_shares SET revoked_at=now() WHERE gateway=$1 AND revoked_at IS NULL`, id); e != nil {
			return nil, e
		}
		if oldCanteen != "" {
			if e = recordGatewayUnbind(ctx, tx, dbid, actor.UserID); e != nil {
				return nil, e
			}
		}
		if e = retireGatewayBindings(ctx, tx, withdrawGatewayRoutes, physicalBinding, dbid); e != nil {
			return nil, e
		}
		archivedID := fmt.Sprintf("%s#archived#%d", id, time.Now().UTC().UnixNano())
		oldDBID := dbid
		if _, e = tx.ExecContext(ctx, `UPDATE gateways SET gateway_id=$2,status='offline',deleted_at=now(),assignment_generation=assignment_generation+1 WHERE id=$1::uuid`, oldDBID, archivedID); e != nil {
			return nil, e
		}
		if e = tx.QueryRowContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,name,status,public_key,hostname,agent_version,kernel_version,lan_ip,reported_lan_cidr,last_heartbeat,uptime_seconds,cpu_percent,memory_total_bytes,memory_used_bytes,assignment_generation)
			SELECT $1,$2::uuid,NULLIF($3,''),'online',public_key,hostname,agent_version,kernel_version,lan_ip,reported_lan_cidr,last_heartbeat,uptime_seconds,cpu_percent,memory_total_bytes,memory_used_bytes,assignment_generation+1 FROM gateways WHERE id=$4::uuid RETURNING id::text`, id, r.CanteenID, r.Name, oldDBID).Scan(&dbid); e != nil {
			return nil, e
		}
		// The physical machine keeps its tsnet identity. Issue a fresh site
		// so addresses from the old organization cannot name the new LAN.
		if _, e = tx.ExecContext(ctx, `UPDATE gateway_headscale_nodes SET gateway_db_id=$1::uuid,via_site=DEFAULT,
 preauth_expires_at=LEAST(preauth_expires_at,now()) WHERE gateway_db_id=$2::uuid`, dbid, oldDBID); e != nil {
			return nil, e
		}
		if _, e = tx.ExecContext(ctx, `DELETE FROM gateway_registry_presence WHERE gateway_id=$1::uuid`, oldDBID); e != nil {
			return nil, e
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO gateway_registry_presence(gateway_id,status,last_heartbeat,updated_at) VALUES($1::uuid,'online',now(),now())`, dbid); e != nil {
			return nil, e
		}
	} else if _, e = tx.ExecContext(ctx, `UPDATE gateways SET canteen_id=$1::uuid,name=NULLIF($2,''),status='online',deleted_at=NULL,deleted_by=NULL WHERE id=$3::uuid`, r.CanteenID, r.Name, dbid); e != nil {
		return nil, e
	}
	if _, e = tx.ExecContext(ctx, `DELETE FROM gateway_allowed_networks WHERE gateway_id=$1::uuid`, dbid); e != nil {
		return nil, e
	}
	for _, n := range r.AllowedNetworks {
		if _, e = tx.ExecContext(ctx, `INSERT INTO gateway_allowed_networks(gateway_id,cidr) VALUES($1::uuid,$2::cidr)`, dbid, n); e != nil {
			return nil, e
		}
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,action,outcome,result,started_at,ended_at) SELECT NULLIF($1,'')::uuid,c.school_id,c.id,$2::uuid,'gateway_bind','success','bound',now(),now() FROM canteens c WHERE c.id=$3::uuid`, actor.UserID, dbid, r.CanteenID); e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	for _, session := range closed {
		a.cancelSessionLocked(session)
	}
	g, e := a.loadGateway(ctx, id)
	if e == nil {
		a.pushAck(id, g)
		if headscaleLANEnabled() {
			a.wakeHeadscaleClientPolicy()
			a.scheduleHeadscaleRefresh(id)
		}
	}
	return g, e
}

func normalizedGatewayName(name, gatewayID string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = gatewayID
	}
	if utf8.RuneCountInString(name) > gatewayNameMaxLength {
		return "", gatewayInputError(fmt.Sprintf("gateway name must be at most %d characters", gatewayNameMaxLength))
	}
	return name, nil
}

func normalizedAllowedNetworks(networks []string) ([]string, error) {
	seen := make(map[string]struct{}, len(networks))
	result := make([]string, 0, len(networks))
	for _, value := range networks {
		_, cidr, err := net.ParseCIDR(strings.TrimSpace(value))
		if err != nil {
			return nil, gatewayInputError(fmt.Sprintf("invalid allowed network: %s", value))
		}
		canonical := cidr.String()
		if _, ok := seen[canonical]; ok {
			continue
		}
		seen[canonical] = struct{}{}
		result = append(result, canonical)
	}
	if networks == nil {
		return nil, gatewayInputError("allowedNetworks is required")
	}
	return result, nil
}

// updateGatewaySettings changes the display, allowed networks, and department
// atomically without changing the physical gateway's organization or lifecycle.
func (a *app) updateGatewaySettings(ctx context.Context, id string, r gatewaySettingsRequest) (*Gateway, error) {
	name, err := normalizedGatewayName(r.Name, id)
	if err != nil {
		return nil, err
	}
	networks, err := normalizedAllowedNetworks(r.AllowedNetworks)
	if err != nil {
		return nil, err
	}
	if r.CanteenID == "" {
		return nil, gatewayInputError("canteenId is required")
	}
	if a.db == nil {
		a.mu.Lock()
		g := a.memory[id]
		if g == nil || g.CanteenID == nil {
			a.mu.Unlock()
			return nil, sql.ErrNoRows
		}
		g.CanteenID = &r.CanteenID
		g.Name, g.AllowedNetworks = name, networks
		copy := *g
		a.mu.Unlock()
		a.pushAck(id, &copy)
		return &copy, nil
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = lockTenantStructure(ctx, tx); err != nil {
		return nil, err
	}
	var dbID, currentOrg, currentDepartment, targetOrg string
	if err = tx.QueryRowContext(ctx, `SELECT g.id::text,c.school_id::text,c.id::text FROM gateways g JOIN canteens c ON c.id=g.canteen_id WHERE g.gateway_id=$1 AND g.deleted_at IS NULL FOR UPDATE OF g`, id).Scan(&dbID, &currentOrg, &currentDepartment); err != nil {
		return nil, err
	}
	if err = tx.QueryRowContext(ctx, gatewayTargetOrgSQL+` FOR SHARE OF c`, r.CanteenID).Scan(&targetOrg); err != nil {
		return nil, gatewayInputError("target department is unavailable")
	}
	if currentOrg != targetOrg || (r.OrganizationID != "" && r.OrganizationID != currentOrg) {
		return nil, gatewayInputError("gateway settings cannot move a gateway across organizations")
	}
	var oldNetworks []string
	rows, err := tx.QueryContext(ctx, `SELECT cidr::text FROM gateway_allowed_networks WHERE gateway_id=$1::uuid ORDER BY cidr`, dbID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var value string
		if err = rows.Scan(&value); err != nil {
			rows.Close()
			return nil, err
		}
		oldNetworks = append(oldNetworks, value)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	networksChanged := len(oldNetworks) != len(networks)
	if !networksChanged {
		for i := range networks {
			if oldNetworks[i] != networks[i] {
				networksChanged = true
				break
			}
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE gateways SET canteen_id=$1::uuid,name=$2 WHERE id=$3::uuid`, r.CanteenID, name, dbID); err != nil {
		return nil, err
	}
	if networksChanged {
		if _, err = tx.ExecContext(ctx, `DELETE FROM gateway_allowed_networks WHERE gateway_id=$1::uuid`, dbID); err != nil {
			return nil, err
		}
		for _, network := range networks {
			if _, err = tx.ExecContext(ctx, `INSERT INTO gateway_allowed_networks(gateway_id,cidr) VALUES($1::uuid,$2::cidr)`, dbID, network); err != nil {
				return nil, err
			}
		}
	}
	closed := []string{}
	if networksChanged || currentDepartment != r.CanteenID {
		actor, _ := ctx.Value(principalKey{}).(loginSession)
		if closed, err = revokeSessions(ctx, tx, "", actor.UserID, true, dbID); err != nil {
			return nil, err
		}
	}
	actor, _ := ctx.Value(principalKey{}).(loginSession)
	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,action,outcome,result,started_at,ended_at) VALUES(NULLIF($1,'')::uuid,$2::uuid,$3::uuid,$4::uuid,'gateway_settings_update','success','updated',now(),now())`, actor.UserID, currentOrg, r.CanteenID, dbID); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	for _, session := range closed {
		a.cancelSessionLocked(session)
	}
	a.wakeHeadscaleClientPolicy()
	if headscaleLANEnabled() {
		a.scheduleHeadscaleRefresh(id)
	}
	g, err := a.loadGateway(ctx, id)
	if err == nil {
		a.pushAck(id, g)
	}
	return g, err
}

// renameGateway intentionally changes only the display name. In particular it
// does not bind, unbind, acknowledge, or revoke active sessions.
func (a *app) renameGateway(ctx context.Context, id, name string) (*Gateway, error) {
	name, err := normalizedGatewayName(name, id)
	if err != nil {
		return nil, err
	}
	if a.db == nil {
		a.mu.Lock()
		g := a.memory[id]
		if g == nil {
			a.mu.Unlock()
			return nil, sql.ErrNoRows
		}
		g.Name = name
		cp := *g
		a.mu.Unlock()
		return &cp, nil
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var dbID string
	if err = tx.QueryRowContext(ctx, `SELECT id::text FROM gateways WHERE gateway_id=$1 FOR UPDATE`, id).Scan(&dbID); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE gateways SET name=$1 WHERE id=$2::uuid`, name, dbID); err != nil {
		return nil, err
	}
	actor, _ := ctx.Value(principalKey{}).(loginSession)
	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,action,outcome,result,started_at,ended_at)
		SELECT NULLIF($1,'')::uuid,c.school_id,g.canteen_id,g.id,'gateway_name_update','success',$3,now(),now()
		FROM gateways g LEFT JOIN canteens c ON c.id=g.canteen_id WHERE g.id=$2::uuid`, actor.UserID, dbID, name); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return a.loadGateway(ctx, id)
}

func (a *app) gatewayName(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPut {
		managementError(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.requireAdmin(w, r) {
		return
	}
	var body gatewayNameRequest
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		managementError(w, "invalid json", http.StatusBadRequest)
		return
	}
	g, err := a.renameGateway(r.Context(), id, body.Name)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		gatewayMutationError(w, err)
		return
	}
	jsonOut(w, a.gatewayView(g))
}

func recordGatewayUnbind(ctx context.Context, tx *sql.Tx, dbid, userID string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO gateway_assignment_history(gateway_id,school_id,canteen_id,generation,state,actor_id)
	SELECT g.id,c.school_id,c.id,g.assignment_generation,'unbound',NULLIF($2,'')::uuid
	FROM gateways g JOIN canteens c ON c.id=g.canteen_id WHERE g.id=$1`, dbid, userID)
	return err
}

// unbind preserves devices, connection settings, and allowed networks for a later rebind.
func (a *app) unbind(ctx context.Context, id string) (*Gateway, error) {
	if a.db == nil {
		a.mu.Lock()
		g := a.memory[id]
		if g == nil {
			a.mu.Unlock()
			return nil, sql.ErrNoRows
		}
		g.CanteenID = nil
		cp := *g
		a.mu.Unlock()
		a.pushAck(id, &cp)
		return &cp, nil
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = lockTenantStructure(ctx, tx); err != nil {
		return nil, err
	}
	var dbid string
	var canteenID sql.NullString
	if err = tx.QueryRowContext(ctx, `SELECT id::text,canteen_id::text FROM gateways WHERE gateway_id=$1 FOR UPDATE`, id).Scan(&dbid, &canteenID); err != nil {
		return nil, err
	}
	closed := []string{}
	if canteenID.Valid {
		if err = retireGatewayBindings(ctx, tx, withdrawGatewayRoutes, physicalBinding, dbid); err != nil {
			return nil, err
		}
		actor, _ := ctx.Value(principalKey{}).(loginSession)
		if closed, err = revokeSessions(ctx, tx, "", actor.UserID, true, dbid); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,action,outcome,result,started_at,ended_at) SELECT NULLIF($1,'')::uuid,c.school_id,c.id,$2::uuid,'gateway_unbind','success','unbound',now(),now() FROM canteens c WHERE c.id=$3::uuid`, actor.UserID, dbid, canteenID.String); err != nil {
			return nil, err
		}
		if err = recordGatewayUnbind(ctx, tx, dbid, actor.UserID); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE gateways SET canteen_id=NULL WHERE id=$1::uuid`, dbid); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	for _, session := range closed {
		a.cancelSessionLocked(session)
	}
	a.wakeHeadscaleClientPolicy()
	g, err := a.loadGateway(ctx, id)
	if err == nil {
		a.pushAck(id, g)
	}
	return g, err
}
func (a *app) pushAck(id string, g *Gateway) {
	a.mu.RLock()
	c := a.conns[id]
	a.mu.RUnlock()
	if c != nil {
		ack := map[string]any{"type": "ACK", "bound": g.CanteenID != nil, "gatewayId": id, "allowedNetworks": g.AllowedNetworks}
		if g.CanteenID != nil && headscaleEnrollmentEnabled() {
			ack["headscaleUrl"] = strings.TrimSpace(os.Getenv("HEADSCALE_URL"))
		}
		_ = writeJSONAgent(c, ack)
	}
}

func (a *app) list(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	ctx := r.Context()
	if a.db == nil {
		a.mu.RLock()
		out := make([]*Gateway, 0, len(a.memory))
		for _, g := range a.memory {
			cp := *g
			out = append(out, &cp)
		}
		a.mu.RUnlock()
		jsonOut(w, out)
		return
	}
	p := principal(r)
	pending := strings.HasSuffix(r.URL.Path, "/pending")
	if pending {
		// Pending inventory is a platform-wide physical registry.  It includes
		// unbound rows (which have no tenant join) and deleted rows that have
		// reappeared, so it must never be filtered through tenantGatewayAllowed.
		// Keep the endpoint itself platform-only rather than silently returning an
		// empty list to a tenant administrator.
		var platform bool
		if err := a.db.QueryRowContext(ctx, `SELECT platform_admin AND NOT disabled AND deleted_at IS NULL FROM users WHERE id::text=$1`, p.UserID).Scan(&platform); err != nil && !errors.Is(err, sql.ErrNoRows) {
			managementError(w, "tenant authorization unavailable", http.StatusServiceUnavailable)
			return
		}
		if !platform {
			managementError(w, "platform administrator role required", http.StatusForbidden)
			return
		}
	}
	rows, e := a.db.QueryContext(ctx, `SELECT g.gateway_id,g.deleted_at IS NOT NULL
		FROM gateways g LEFT JOIN gateway_registry_presence presence ON presence.gateway_id=g.id
		WHERE (NOT $1 AND g.deleted_at IS NULL)
		   OR ($1 AND (
			(g.deleted_at IS NULL AND g.canteen_id IS NULL)
			OR (g.deleted_at IS NOT NULL AND presence.status='pending' AND presence.reappeared_at IS NOT NULL AND presence.reappeared_at>=g.deleted_at)
		)) ORDER BY g.created_at DESC`, pending)
	if e != nil {
		managementQueryError(w, e)
		return
	}
	defer rows.Close()
	out := []*Gateway{}
	for rows.Next() {
		var id string
		var deleted bool
		if rows.Scan(&id, &deleted) == nil {
			// The pending endpoint was authorized above.  For the regular list,
			// retain the existing tenant boundary for every active gateway.
			view := pending
			if !pending && !deleted {
				view, _ = a.tenantGatewayAllowed(ctx, p.UserID, id, "gateway.read")
			}
			if !view {
				continue
			}
			operate := false
			if !deleted {
				operate, _ = a.tenantGatewayAllowed(ctx, p.UserID, id, "gateway.scan")
			}
			if g, x := a.loadGateway(ctx, id); x == nil {
				g.CanScan = operate && g.Status == "online" && g.CanteenID != nil
				out = append(out, a.gatewayView(g))
			}
		}
	}
	jsonOut(w, out)
}

type gatewayInputError string

func (e gatewayInputError) Error() string { return string(e) }

func gatewayMutationError(w http.ResponseWriter, err error) {
	var input gatewayInputError
	if errors.As(err, &input) {
		managementError(w, input.Error(), http.StatusBadRequest)
		return
	}
	managementQueryError(w, err)
}
