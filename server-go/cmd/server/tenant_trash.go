package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
)

var errDepartmentTreeHasBoundGateway = errors.New("department tree has bound gateway")

// tenantStructureLock serializes a gateway assignment with every operation
// that can remove its target department.  Gateway updates lock the gateway
// row first, while a recursive department delete naturally locks canteens
// first; using this transaction-scoped lock ahead of either row lock prevents
// that opposite order from deadlocking or leaving a just-bound gateway in a
// deleted tree.
const tenantStructureLock = 804617265

func lockTenantStructure(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, tenantStructureLock)
	return err
}

// tenantOrganizationTrash is the platform recycle-bin index.  A deleted
// organization has no active membership by design, so an org_admin cannot use
// a stale former grant to enumerate or restore it; platform administrators
// are the recovery authority.
func (a *app) tenantOrganizationTrash(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.requireTenantPlatformAdmin(w, r) {
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `SELECT id::text,name,deleted_at,COALESCE(trash_batch::text,'') FROM schools WHERE deleted_at IS NOT NULL ORDER BY deleted_at DESC`)
	if err != nil {
		http.Error(w, "organization trash unavailable", http.StatusServiceUnavailable)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, batch string
		var deletedAt any
		if err := rows.Scan(&id, &name, &deletedAt, &batch); err != nil {
			http.Error(w, "organization trash unavailable", 503)
			return
		}
		item := map[string]any{"id": id, "name": name, "kind": "organization", "deletedAt": deletedAt}
		if batch != "" {
			item["trashBatch"] = batch
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		http.Error(w, "organization trash unavailable", 503)
		return
	}
	jsonOut(w, out)
}

// tenantTrash serves the organization-scoped recycle bin.  Gateway entries
// intentionally have their own handler: restoring a physical registry record
// must not overwrite a later assignment to another organization.
func (a *app) tenantTrash(w http.ResponseWriter, r *http.Request, organizationID string) {
	if !a.requireTenantOrganizationAdmin(w, r, organizationID) {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Query().Get("kind") != "department" {
		http.Error(w, "only department trash is available", http.StatusBadRequest)
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `SELECT id::text,name,COALESCE(parent_id::text,''),deleted_at FROM canteens WHERE school_id=$1::uuid AND deleted_at IS NOT NULL ORDER BY deleted_at DESC`, organizationID)
	if err != nil {
		http.Error(w, "trash unavailable", http.StatusServiceUnavailable)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, parent string
		var deletedAt any
		if err := rows.Scan(&id, &name, &parent, &deletedAt); err != nil {
			http.Error(w, "trash unavailable", 503)
			return
		}
		item := map[string]any{"id": id, "name": name, "kind": "department", "deletedAt": deletedAt}
		if parent != "" {
			item["parentId"] = parent
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		http.Error(w, "trash unavailable", 503)
		return
	}
	jsonOut(w, out)
}

func (a *app) tenantTrashRestore(w http.ResponseWriter, r *http.Request, organizationID, kind, id string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.requireTenantOrganizationAdmin(w, r, organizationID) {
		return
	}
	if kind != "department" {
		http.Error(w, "unknown trash kind", http.StatusBadRequest)
		return
	}
	if err := a.tenantRestoreDepartmentTree(r.Context(), organizationID, id); err == sql.ErrNoRows {
		http.NotFound(w, r)
		return
	} else if err != nil {
		http.Error(w, "department restore failed", 503)
		return
	}
	jsonOut(w, map[string]any{"id": id, "organizationId": organizationID, "state": "active"})
}

// tenantTrashPurge permanently removes one already-trashed department batch.
// It deliberately refuses a tree that still owns a gateway: physical gateways
// have their own guarded purge path so a later reassignment is never erased.
func (a *app) tenantTrashPurge(w http.ResponseWriter, r *http.Request, organizationID, kind, id string) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.requireTenantOrganizationAdmin(w, r, organizationID) {
		return
	}
	if kind != "department" {
		http.Error(w, "unknown trash kind", http.StatusBadRequest)
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "department purge unavailable", 503)
		return
	}
	defer tx.Rollback()
	if err = lockTenantStructure(r.Context(), tx); err != nil {
		http.Error(w, "department purge unavailable", 503)
		return
	}
	var batch string
	if err = tx.QueryRowContext(r.Context(), `SELECT COALESCE(trash_batch::text,'') FROM canteens WHERE id::text=$1 AND school_id::text=$2 AND deleted_at IS NOT NULL FOR UPDATE`, id, organizationID).Scan(&batch); err != nil || batch == "" {
		http.NotFound(w, r)
		return
	}
	var gateways int
	if err = tx.QueryRowContext(r.Context(), `SELECT count(*) FROM gateways g JOIN canteens c ON c.id=g.canteen_id WHERE c.school_id::text=$1 AND c.trash_batch::text=$2 AND g.deleted_at IS NULL`, organizationID, batch).Scan(&gateways); err != nil {
		http.Error(w, "department purge unavailable", 503)
		return
	}
	if gateways != 0 {
		http.Error(w, "该部门仍有关联网关，无法彻底删除；请先恢复部门并处理网关绑定", http.StatusConflict)
		return
	}
	if err = retireGatewayBindings(r.Context(), tx, purgeGatewayNodes, schoolBindings+` AND c.trash_batch::text=$2 AND g.deleted_at IS NOT NULL`, organizationID, batch); err != nil {
		http.Error(w, "department purge failed", 503)
		return
	}
	// Only physical records that remain soft-deleted and still point into this
	// deletion batch are removable. A re-bound gateway has deleted_at cleared or
	// a different canteen_id and is intentionally preserved.
	for _, q := range []string{
		`DELETE FROM ssh_connection_settings s USING gateways g,canteens c WHERE (s.gateway_id=g.id OR s.device_id IN (SELECT d.id FROM devices d WHERE d.gateway_id=g.id)) AND g.canteen_id=c.id AND c.school_id::text=$1 AND c.trash_batch::text=$2 AND g.deleted_at IS NOT NULL`,
		`DELETE FROM remote_sessions s USING gateways g,canteens c WHERE s.gateway_id=g.id AND g.canteen_id=c.id AND c.school_id::text=$1 AND c.trash_batch::text=$2 AND g.deleted_at IS NOT NULL`,
		`DELETE FROM devices d USING gateways g,canteens c WHERE d.gateway_id=g.id AND g.canteen_id=c.id AND c.school_id::text=$1 AND c.trash_batch::text=$2 AND g.deleted_at IS NOT NULL`,
		`DELETE FROM gateway_assignment_history h USING gateways g,canteens c WHERE h.gateway_id=g.id AND g.canteen_id=c.id AND c.school_id::text=$1 AND c.trash_batch::text=$2 AND g.deleted_at IS NOT NULL`,
		`DELETE FROM gateways g USING canteens c WHERE g.canteen_id=c.id AND c.school_id::text=$1 AND c.trash_batch::text=$2 AND g.deleted_at IS NOT NULL`,
	} {
		if _, err = tx.ExecContext(r.Context(), q, organizationID, batch); err != nil {
			http.Error(w, "department purge failed", 503)
			return
		}
	}
	if _, err = tx.ExecContext(r.Context(), `DELETE FROM canteens WHERE school_id::text=$1 AND trash_batch::text=$2`, organizationID, batch); err != nil {
		http.Error(w, "department purge failed", 503)
		return
	}
	if err = tx.Commit(); err != nil {
		http.Error(w, "department purge failed", 503)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) tenantTrashOrganizationPurge(w http.ResponseWriter, r *http.Request, organizationID string) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.requireTenantPlatformAdmin(w, r) {
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "organization purge unavailable", 503)
		return
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(r.Context(), `SELECT pg_advisory_xact_lock(hashtext($1))`, organizationID); err != nil {
		http.Error(w, "organization purge unavailable", 503)
		return
	}
	var exists bool
	if err = tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM schools WHERE id::text=$1 AND deleted_at IS NOT NULL FOR UPDATE)`, organizationID).Scan(&exists); err != nil || !exists {
		http.NotFound(w, r)
		return
	}
	if err = purgeTenantOrganizationNow(r.Context(), tx, organizationID); err != nil {
		http.Error(w, "organization purge failed", 503)
		return
	}
	if err = tx.Commit(); err != nil {
		http.Error(w, "organization purge failed", 503)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func purgeTenantOrganizationNow(ctx context.Context, tx *sql.Tx, organizationID string) error {
	if err := retireGatewayBindings(ctx, tx, purgeGatewayNodes, schoolBindings, organizationID); err != nil {
		return err
	}
	queries := []string{
		`DELETE FROM ssh_connection_settings s USING gateways g,canteens c WHERE (s.gateway_id=g.id OR s.device_id IN (SELECT d.id FROM devices d WHERE d.gateway_id=g.id)) AND g.canteen_id=c.id AND c.school_id::text=$1`,
		`DELETE FROM remote_sessions s USING gateways g,canteens c WHERE s.gateway_id=g.id AND g.canteen_id=c.id AND c.school_id::text=$1`,
		`DELETE FROM ssh_identities WHERE school_id::text=$1`, `DELETE FROM devices d USING gateways g,canteens c WHERE d.gateway_id=g.id AND g.canteen_id=c.id AND c.school_id::text=$1`,
		`DELETE FROM gateway_assignment_history h USING gateways g,canteens c WHERE h.gateway_id=g.id AND g.canteen_id=c.id AND c.school_id::text=$1`, `DELETE FROM gateways g USING canteens c WHERE g.canteen_id=c.id AND c.school_id::text=$1`,
		`DELETE FROM organization_memberships WHERE school_id::text=$1`, `DELETE FROM organization_roles WHERE school_id::text=$1`, `DELETE FROM canteens WHERE school_id::text=$1`, `DELETE FROM schools WHERE id::text=$1 AND deleted_at IS NOT NULL`}
	for _, q := range queries {
		if _, err := tx.ExecContext(ctx, q, organizationID); err != nil {
			return err
		}
	}
	return nil
}

// tenantTrashDepartmentTree captures the active and suspended portion of a
// subtree in one deletion batch.  trash_prior_state makes a later restore
// precise: suspended descendants return suspended, while already-trashed
// descendants are untouched and remain outside this batch.
func (a *app) tenantTrashDepartmentTree(ctx context.Context, organizationID, id, actorID string) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = lockTenantStructure(ctx, tx); err != nil {
		return err
	}
	var batch string
	// Guard the whole recursive tree before trashing it.  Purge must preserve
	// live/rebound gateways, so allowing this delete would strand the batch.
	var gatewayID string
	err = tx.QueryRowContext(ctx, "WITH RECURSIVE tree AS (SELECT id FROM canteens WHERE id::text=$1 AND school_id::text=$2 UNION ALL SELECT c.id FROM canteens c JOIN tree t ON c.parent_id=t.id) SELECT g.id::text FROM gateways g JOIN tree t ON t.id=g.canteen_id WHERE g.deleted_at IS NULL LIMIT 1 FOR KEY SHARE", id, organizationID).Scan(&gatewayID)
	if err == nil {
		return errDepartmentTreeHasBoundGateway
	}
	if err != sql.ErrNoRows {
		return err
	}
	if err = tx.QueryRowContext(ctx, `SELECT gen_random_uuid()::text`).Scan(&batch); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `WITH RECURSIVE tree AS (SELECT id FROM canteens WHERE id::text=$1 AND school_id::text=$2 UNION ALL SELECT c.id FROM canteens c JOIN tree t ON c.parent_id=t.id) UPDATE canteens SET trash_prior_state=state,state='trashed',deleted_at=now(),deleted_by=NULLIF($3,'')::uuid,trash_batch=$4::uuid WHERE id IN (SELECT id FROM tree) AND state IN ('active','suspended') AND deleted_at IS NULL`, id, organizationID, actorID, batch)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return a.revokeUnauthorizedOrganizationSessions(ctx, organizationID)
}

func (a *app) tenantRestoreDepartmentTree(ctx context.Context, organizationID, id string) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var batch string
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(trash_batch::text,'') FROM canteens WHERE id::text=$1 AND school_id::text=$2 AND deleted_at IS NOT NULL AND deleted_at>now()-interval '30 days' FOR UPDATE`, id, organizationID).Scan(&batch); err != nil {
		return err
	}
	if batch == "" {
		return sql.ErrNoRows
	}
	_, err = tx.ExecContext(ctx, `UPDATE canteens SET state=trash_prior_state,trash_prior_state=NULL,deleted_at=NULL,deleted_by=NULL,trash_batch=NULL WHERE school_id::text=$1 AND trash_batch::text=$2`, organizationID, batch)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return a.revokeUnauthorizedOrganizationSessions(ctx, organizationID)
}

// tenantTrashOrganization is deliberately separate from the normal
// organization CRUD route.  It never deletes global users and closes only
// sessions routed through this organization before making the organization
// unavailable to the tenant gate.
func (a *app) tenantTrashOrganization(w http.ResponseWriter, r *http.Request, organizationID string, restore bool) {
	if restore {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", 405)
			return
		}
		if !a.requireTenantPlatformAdmin(w, r) {
			return
		}
		tx, err := a.db.BeginTx(r.Context(), nil)
		if err != nil {
			http.Error(w, "organization restore failed", 503)
			return
		}
		defer tx.Rollback()
		var batch string
		err = tx.QueryRowContext(r.Context(), `WITH prior AS (SELECT trash_batch FROM schools WHERE id::text=$1 AND deleted_at IS NOT NULL AND deleted_at>now()-interval '30 days' FOR UPDATE), restored AS (UPDATE schools SET deleted_at=NULL,deleted_by=NULL,suspended_at=NULL,trash_batch=NULL WHERE id::text=$1 AND EXISTS(SELECT 1 FROM prior) RETURNING id) SELECT COALESCE(prior.trash_batch::text,'') FROM prior JOIN restored ON true`, organizationID).Scan(&batch)
		if err != nil {
			http.Error(w, "organization restore failed", 503)
			return
		}
		if batch == "" {
			http.Error(w, "organization restore failed", 409)
			return
		}
		// Only rows carrying this deletion token are restored.  A child that was
		// independently suspended or trashed beforehand has no matching token.
		for _, q := range []string{
			`UPDATE organization_memberships SET state='active',deleted_at=NULL,trash_batch=NULL,updated_at=now() WHERE school_id::text=$1 AND trash_batch::text=$2`,
			`UPDATE organization_roles SET state='active',deleted_at=NULL,trash_batch=NULL WHERE school_id::text=$1 AND trash_batch::text=$2`,
			`UPDATE canteens SET state='active',deleted_at=NULL,deleted_by=NULL,trash_batch=NULL WHERE school_id::text=$1 AND trash_batch::text=$2`,
			`UPDATE ssh_identities SET trash_batch=NULL WHERE school_id::text=$1 AND trash_batch::text=$2`,
		} {
			if _, err = tx.ExecContext(r.Context(), q, organizationID, batch); err != nil {
				http.Error(w, "organization restore failed", 503)
				return
			}
		}
		if err = tx.Commit(); err != nil {
			http.Error(w, "organization restore failed", 503)
			return
		}
		a.wakeHeadscaleClientPolicy()
		if err := a.scheduleTenantHeadscaleRefresh(r.Context(), organizationID, ""); err != nil {
			http.Error(w, "organization restored but gateway refresh failed", 503)
			return
		}
		jsonOut(w, map[string]any{"id": organizationID, "state": "active"})
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", 405)
		return
	}
	if !a.requireTenantOrganizationAdmin(w, r, organizationID) {
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "organization trash unavailable", 503)
		return
	}
	defer tx.Rollback()
	if err = lockTenantStructure(r.Context(), tx); err != nil {
		http.Error(w, "organization trash unavailable", 503)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `SELECT pg_advisory_xact_lock(hashtext($1))`, organizationID); err != nil {
		http.Error(w, "organization trash unavailable", 503)
		return
	}
	var batch string
	if err = tx.QueryRowContext(r.Context(), `SELECT gen_random_uuid()::text`).Scan(&batch); err != nil {
		http.Error(w, "organization trash failed", 503)
		return
	}
	if err = retireGatewayBindings(r.Context(), tx, withdrawGatewayRoutes, schoolBindings, organizationID); err != nil {
		http.Error(w, "organization gateway routes could not be revoked", 503)
		return
	}
	res, err := tx.ExecContext(r.Context(), `UPDATE schools SET deleted_at=now(),deleted_by=NULLIF($2,'')::uuid,suspended_at=now(),trash_batch=$3::uuid WHERE id::text=$1 AND deleted_at IS NULL`, organizationID, principal(r).UserID, batch)
	if err != nil {
		http.Error(w, "organization trash failed", 503)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		http.NotFound(w, r)
		return
	}
	// These are organization relations, never global user records. The batch
	// marks only rows changed by this cascade for a precise later restore.
	if _, err = tx.ExecContext(r.Context(), `UPDATE organization_memberships SET state='trashed',deleted_at=now(),trash_batch=$2::uuid,updated_at=now() WHERE school_id::text=$1 AND deleted_at IS NULL`, organizationID, batch); err != nil {
		http.Error(w, "organization trash failed", 503)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `UPDATE organization_roles SET state='trashed',deleted_at=now(),trash_batch=$2::uuid WHERE school_id::text=$1 AND deleted_at IS NULL`, organizationID, batch); err != nil {
		http.Error(w, "organization trash failed", 503)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `UPDATE canteens SET state='trashed',deleted_at=now(),deleted_by=NULLIF($2,'')::uuid,trash_batch=$3::uuid WHERE school_id::text=$1 AND deleted_at IS NULL`, organizationID, principal(r).UserID, batch); err != nil {
		http.Error(w, "organization trash failed", 503)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `UPDATE ssh_identities SET trash_batch=$2::uuid WHERE school_id::text=$1 AND trash_batch IS NULL`, organizationID, batch); err != nil {
		http.Error(w, "organization trash failed", 503)
		return
	}
	closed, err := tenantTrashOrganizationSessions(r.Context(), tx, organizationID)
	if err != nil || tx.Commit() != nil {
		http.Error(w, "organization trash failed", 503)
		return
	}
	for _, id := range closed {
		a.cancelSessionLocked(id)
	}
	a.wakeHeadscaleClientPolicy()
	if err := a.scheduleTenantHeadscaleRefresh(r.Context(), organizationID, ""); err != nil {
		http.Error(w, "organization trashed but gateway refresh failed", 503)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func tenantTrashOrganizationSessions(ctx context.Context, tx *sql.Tx, organizationID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `WITH ended AS (UPDATE remote_sessions s SET status='closed',last_active_at=now(),ended_at=now() FROM gateways g JOIN canteens c ON c.id=g.canteen_id WHERE s.gateway_id=g.id AND c.school_id::text=$1 AND s.status IN ('created','active') RETURNING s.id::text) SELECT id FROM ended`, organizationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// purgeTenantTrash is intended for a scheduler hook. Audit rows are never
// deleted; their immutable IDs remain meaningful after operational data is
// purged. Each organization is handled in one transaction, so an FK surprise
// rolls back that organization rather than leaving credentials half-cleared.
func (a *app) purgeTenantTrash(ctx context.Context) (int64, error) {
	if a.db == nil {
		return 0, sql.ErrConnDone
	}
	// Delete old department trees bottom-up in this scheduler pass.  A single
	// DELETE only sees the pre-statement children, leaving a trashed root for a
	// later tick; repeat until no eligible leaves remain so a 30-day batch does
	// not strand its parent or credentials behind it.
	var n int64
	for {
		res, err := a.db.ExecContext(ctx, `DELETE FROM canteens c WHERE c.deleted_at<now()-interval '30 days' AND NOT EXISTS(SELECT 1 FROM canteens child WHERE child.parent_id=c.id) AND NOT EXISTS(SELECT 1 FROM gateways g WHERE g.canteen_id=c.id)`)
		if err != nil {
			return n, err
		}
		deleted, err := res.RowsAffected()
		if err != nil {
			return n, err
		}
		n += deleted
		if deleted == 0 {
			break
		}
	}
	rows, err := a.db.QueryContext(ctx, `SELECT id::text FROM schools WHERE deleted_at<now()-interval '30 days' ORDER BY deleted_at LIMIT 32`)
	if err != nil {
		return n, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return n, err
		}
		tx, e := a.db.BeginTx(ctx, nil)
		if e != nil {
			return n, e
		}
		e = purgeTenantOrganization(ctx, tx, id)
		if errors.Is(e, sql.ErrNoRows) {
			_ = tx.Rollback()
			continue
		}
		if e == nil {
			e = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
		if e != nil {
			return n, e
		}
		n++
	}
	return n, rows.Err()
}

func purgeTenantOrganization(ctx context.Context, tx *sql.Tx, organizationID string) error {
	var lockedID string
	if err := tx.QueryRowContext(ctx, `SELECT id::text FROM schools WHERE id::text=$1 AND deleted_at<now()-interval '30 days' FOR UPDATE`, organizationID).Scan(&lockedID); err != nil {
		return err
	}
	if err := retireGatewayBindings(ctx, tx, purgeGatewayNodes, schoolBindings, organizationID); err != nil {
		return err
	}
	queries := []string{
		`DELETE FROM ssh_connection_settings s USING gateways g,canteens c WHERE (s.gateway_id=g.id OR s.device_id IN (SELECT d.id FROM devices d WHERE d.gateway_id=g.id)) AND g.canteen_id=c.id AND c.school_id::text=$1`,
		`DELETE FROM remote_sessions s USING gateways g,canteens c WHERE s.gateway_id=g.id AND g.canteen_id=c.id AND c.school_id::text=$1`,
		`DELETE FROM ssh_identities WHERE school_id::text=$1`,
		`DELETE FROM devices d USING gateways g,canteens c WHERE d.gateway_id=g.id AND g.canteen_id=c.id AND c.school_id::text=$1`,
		`DELETE FROM gateway_assignment_history h USING gateways g,canteens c WHERE h.gateway_id=g.id AND g.canteen_id=c.id AND c.school_id::text=$1`,
		`DELETE FROM gateways g USING canteens c WHERE g.canteen_id=c.id AND c.school_id::text=$1`,
		`DELETE FROM organization_memberships WHERE school_id::text=$1`,
		`DELETE FROM organization_roles WHERE school_id::text=$1`,
		`DELETE FROM canteens WHERE school_id::text=$1`,
		`DELETE FROM schools WHERE id::text=$1 AND deleted_at<now()-interval '30 days'`,
	}
	for _, q := range queries {
		if _, err := tx.ExecContext(ctx, q, organizationID); err != nil {
			return err
		}
	}
	return nil
}
