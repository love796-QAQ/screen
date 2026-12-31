package main

import (
	"database/sql"
	"net/http"
)

// tenantGatewayTrashList exposes only trashed rows owned by this organization.
func (a *app) tenantGatewayTrashList(w http.ResponseWriter, r *http.Request, organizationID string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	if !a.requireTenantOrganizationAdmin(w, r, organizationID) {
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `SELECT g.gateway_id,COALESCE(g.name,''),g.deleted_at FROM gateways g
 JOIN LATERAL (SELECT school_id FROM gateway_assignment_history WHERE gateway_id=g.id ORDER BY id DESC LIMIT 1) h ON true
 WHERE h.school_id::text=$1 AND g.deleted_at IS NOT NULL AND g.canteen_id IS NULL AND g.gateway_id NOT LIKE '%#archived#%' ORDER BY g.deleted_at DESC`, organizationID)
	if err != nil {
		http.Error(w, "gateway trash unavailable", 503)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name string
		var deleted any
		if rows.Scan(&id, &name, &deleted) == nil {
			out = append(out, map[string]any{"id": id, "gatewayId": id, "name": name, "kind": "gateway", "deletedAt": deleted})
		}
	}
	jsonOut(w, out)
}

// tenantGatewayTrash accepts only an unbound physical registry row. Devices
// and credentials remain attached to the trashed business record.
func (a *app) tenantGatewayTrash(w http.ResponseWriter, r *http.Request, physicalID string) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", 405)
		return
	}
	if !a.auth(w, r) {
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "gateway trash unavailable", 503)
		return
	}
	defer tx.Rollback()
	var dbID, org string
	err = tx.QueryRowContext(r.Context(), `SELECT g.id::text,COALESCE(h.school_id::text,'') FROM gateways g LEFT JOIN LATERAL (SELECT school_id FROM gateway_assignment_history WHERE gateway_id=g.id ORDER BY id DESC LIMIT 1) h ON true WHERE g.gateway_id=$1 AND g.canteen_id IS NULL AND g.deleted_at IS NULL FOR UPDATE OF g`, physicalID).Scan(&dbID, &org)
	if err == sql.ErrNoRows {
		http.NotFound(w, r)
		return
	}
	if err != nil || org == "" {
		http.Error(w, "gateway trash unavailable", 503)
		return
	}
	if !a.requireTenantOrganizationAdmin(w, r, org) {
		return
	}
	if err = retireGatewayBindings(r.Context(), tx, withdrawGatewayRoutes, physicalBinding, dbID); err != nil {
		http.Error(w, "gateway authorization could not be revoked", 503)
		return
	}
	var batch string
	if err = tx.QueryRowContext(r.Context(), `SELECT gen_random_uuid()::text`).Scan(&batch); err != nil {
		http.Error(w, "gateway trash unavailable", 503)
		return
	}
	res, err := tx.ExecContext(r.Context(), `UPDATE gateways SET deleted_at=now(),deleted_by=NULLIF($2,'')::uuid,status='pending',trash_batch=$3::uuid WHERE gateway_id=$1 AND canteen_id IS NULL AND deleted_at IS NULL`, physicalID, principal(r).UserID, batch)
	if err != nil {
		http.Error(w, "gateway trash failed", 503)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		http.NotFound(w, r)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `INSERT INTO gateway_assignment_history(gateway_id,school_id,canteen_id,generation,state) SELECT g.id,$2::uuid,NULL,g.assignment_generation,'trashed' FROM gateways g WHERE g.gateway_id=$1`, physicalID, org); err != nil {
		http.Error(w, "gateway trash failed", 503)
		return
	}
	if err = tx.Commit(); err != nil {
		http.Error(w, "gateway trash failed", 503)
		return
	}
	a.wakeHeadscaleClientPolicy()
	w.WriteHeader(204)
}

// platformGatewayTrash removes only an unbound physical registry row from the
// platform inventory. It is deliberately a soft delete: device and connection
// configuration survive, and a later authenticated agent report reintroduces
// the row as pending for an explicit rebind.
func (a *app) platformGatewayTrash(w http.ResponseWriter, r *http.Request, physicalID string) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.requireTenantPlatformAdmin(w, r) {
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "gateway delete unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	var dbID string
	err = tx.QueryRowContext(r.Context(), `SELECT id::text FROM gateways WHERE gateway_id=$1 AND canteen_id IS NULL AND deleted_at IS NULL FOR UPDATE`, physicalID).Scan(&dbID)
	if err == sql.ErrNoRows {
		http.Error(w, "only an unbound gateway may be deleted", http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, "gateway delete unavailable", http.StatusServiceUnavailable)
		return
	}
	if err = retireGatewayBindings(r.Context(), tx, withdrawGatewayRoutes, physicalBinding, dbID); err != nil {
		http.Error(w, "gateway authorization could not be revoked", http.StatusServiceUnavailable)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `UPDATE gateways SET deleted_at=now(),deleted_by=NULLIF($2,'')::uuid,status='pending',trash_batch=gen_random_uuid() WHERE id=$1::uuid`, dbID, principal(r).UserID); err != nil {
		http.Error(w, "gateway delete failed", http.StatusServiceUnavailable)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `UPDATE gateway_registry_presence SET status='pending',reappeared_at=NULL,updated_at=now() WHERE gateway_id=$1::uuid`, dbID); err != nil {
		http.Error(w, "gateway delete failed", http.StatusServiceUnavailable)
		return
	}
	if err = tx.Commit(); err != nil {
		http.Error(w, "gateway delete failed", http.StatusServiceUnavailable)
		return
	}
	a.wakeHeadscaleClientPolicy()
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) tenantGatewayRestore(w http.ResponseWriter, r *http.Request, physicalID string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	if !a.requireTenantPlatformAdmin(w, r) {
		return
	}
	res, err := a.db.ExecContext(r.Context(), `UPDATE gateways SET deleted_at=NULL,deleted_by=NULL,trash_batch=NULL,status='pending' WHERE gateway_id=$1 AND gateway_id NOT LIKE '%#archived#%' AND canteen_id IS NULL AND deleted_at IS NOT NULL AND deleted_at>now()-interval '30 days'`, physicalID)
	if err != nil {
		http.Error(w, "gateway restore failed", 503)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		http.NotFound(w, r)
		return
	}
	a.wakeHeadscaleClientPolicy()
	jsonOut(w, map[string]any{"gatewayId": physicalID, "status": "pending"})
}

// tenantGatewayPurge destroys only the same still-trashed, unbound registry
// row.  The row lock and predicates make a concurrent rebind/reappearance a
// conflict rather than deleting its newly assigned operational data.
func (a *app) tenantGatewayPurge(w http.ResponseWriter, r *http.Request, physicalID string) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.requireTenantPlatformAdmin(w, r) {
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "gateway purge unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	var dbID string
	err = tx.QueryRowContext(r.Context(), `SELECT id::text FROM gateways WHERE gateway_id=$1 AND deleted_at IS NOT NULL AND canteen_id IS NULL FOR UPDATE`, physicalID).Scan(&dbID)
	if err == sql.ErrNoRows {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "gateway purge unavailable", http.StatusServiceUnavailable)
		return
	}
	if err = retireGatewayBindings(r.Context(), tx, purgeGatewayNodes, physicalBinding, dbID); err != nil {
		http.Error(w, "gateway purge failed", http.StatusServiceUnavailable)
		return
	}
	// Credentials and session records must go before the physical registry;
	// audit_logs deliberately do not participate and retain their references.
	for _, q := range []string{
		`DELETE FROM ssh_connection_settings WHERE gateway_id=$1::uuid OR device_id IN (SELECT id FROM devices WHERE gateway_id=$1::uuid)`,
		`DELETE FROM remote_sessions WHERE gateway_id=$1::uuid`,
		`DELETE FROM devices WHERE gateway_id=$1::uuid`,
		`DELETE FROM gateway_assignment_history WHERE gateway_id=$1::uuid`,
		`DELETE FROM gateway_registry_presence WHERE gateway_id=$1::uuid`,
		`DELETE FROM gateways WHERE id=$1::uuid AND deleted_at IS NOT NULL AND canteen_id IS NULL`,
	} {
		if _, err = tx.ExecContext(r.Context(), q, dbID); err != nil {
			http.Error(w, "gateway purge failed", http.StatusServiceUnavailable)
			return
		}
	}
	if err = tx.Commit(); err != nil {
		http.Error(w, "gateway purge failed", http.StatusServiceUnavailable)
		return
	}
	a.wakeHeadscaleClientPolicy()
	w.WriteHeader(http.StatusNoContent)
}
