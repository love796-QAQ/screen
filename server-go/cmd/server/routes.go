package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

func (a *app) managementRoutes() *http.ServeMux {
	mux := http.NewServeMux()
	a.installShares(mux)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		pgOK := a.db != nil && a.db.PingContext(ctx) == nil
		redisOK := false
		if a.redis != nil {
			redisOK = a.redis.Ping(ctx).Err() == nil
		}
		w.Header().Set("Content-Type", "application/json")
		if !pgOK || !redisOK {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		jsonOut(w, healthzPayload(pgOK, redisOK))
	})
	mux.HandleFunc("GET /admin", managementPage("/web/admin.html"))
	mux.HandleFunc("GET /admin/", managementPage("/web/admin.html"))
	mux.HandleFunc("GET /terminal.html", managementPage("/web/terminal.html"))
	mux.HandleFunc("/terminal-config/", a.terminalConfig)
	mux.HandleFunc("/api/v1/terminal-config/", a.terminalConfig)
	mux.HandleFunc("/api/v1/admin/agent-update", a.adminAgentUpdate)
	mux.HandleFunc("/api/v1/admin/terminal-updates", a.adminTerminalUpdates)
	mux.HandleFunc("/api/v1/admin/security-settings", a.adminSecuritySettings)
	mux.HandleFunc("/api/v1/admin/terminal-updates/", a.adminTerminalUpdates)
	mux.HandleFunc("/api/v1/admin/headscale/status", a.adminHeadscaleStatus)
	mux.HandleFunc("/api/v1/admin/headscale/nodes", a.adminHeadscaleNodes)
	mux.HandleFunc("/api/v1/admin/headscale/clients", a.adminHeadscaleClients)
	mux.HandleFunc("/api/v1/me/headscale/clients", a.myHeadscaleClients)
	mux.HandleFunc("/api/v1/admin/headscale/derp", a.adminHeadscaleDERP)
	mux.HandleFunc("/api/v1/admin/headscale/client-grants", a.adminHeadscaleClientGrants)
	mux.HandleFunc("/api/v1/admin/headscale/lan-grants", a.adminHeadscaleLANGrants)
	mux.HandleFunc("/api/v1/terminal-updates/", a.publicTerminalUpdates)
	mux.HandleFunc("GET /sftp.html", managementPage("/web/sftp.html"))
	mux.HandleFunc("/agent/connect", a.ws)
	mux.HandleFunc("/api/v1/auth/login", a.login)
	mux.HandleFunc("/api/v1/auth/logout", a.logout)
	mux.HandleFunc("/api/v1/auth/change-password", a.changeOwnPassword)
	mux.HandleFunc("/api/v1/auth/me", a.me)
	mux.HandleFunc("/api/v1/auth/activity", a.activity)
	mux.HandleFunc("/api/v1/users", a.users)
	mux.HandleFunc("/api/v1/users/", a.userDetail)
	mux.HandleFunc("/api/v1/platform-administrators", a.platformAdministrators)
	mux.HandleFunc("/api/v1/platform-administrators/", a.platformAdministratorDetail)
	mux.HandleFunc("/api/v1/accounts", a.tenantAccounts)
	mux.HandleFunc("/api/v1/ssh-identities", a.sshIdentities)
	mux.HandleFunc("/api/v1/ssh-identities/", func(w http.ResponseWriter, r *http.Request) {
		a.sshIdentityDetail(w, r, strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/ssh-identities/"), "/"))
	})
	mux.HandleFunc("/api/v1/schools", a.schools)
	mux.HandleFunc("/api/v1/canteens", a.canteens)
	mux.HandleFunc("/api/v1/organization-directory", a.tenantOrganizationDirectory)
	mux.HandleFunc("/api/v1/organizations", a.tenantOrganizations)
	mux.HandleFunc("/api/v1/trash/organizations", a.tenantOrganizationTrash)
	mux.HandleFunc("/api/v1/organizations/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/organizations/"), "/")
		if strings.Contains(p, "/trash/") {
			parts := strings.SplitN(p, "/trash/", 2)
			bits := strings.Split(strings.Trim(parts[1], "/"), "/")
			if len(bits) == 3 && bits[2] == "restore" {
				a.tenantTrashRestore(w, r, parts[0], bits[0], bits[1])
				return
			}
			if len(bits) == 3 && bits[2] == "purge" {
				a.tenantTrashPurge(w, r, parts[0], bits[0], bits[1])
				return
			}
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(p, "/trash") {
			org := strings.TrimSuffix(p, "/trash")
			if r.URL.Query().Get("kind") == "gateway" {
				a.tenantGatewayTrashList(w, r, org)
			} else {
				a.tenantTrash(w, r, org)
			}
			return
		}
		if strings.HasSuffix(p, "/restore") {
			a.tenantTrashOrganization(w, r, strings.TrimSuffix(p, "/restore"), true)
			return
		}
		if strings.HasSuffix(p, "/purge") {
			a.tenantTrashOrganizationPurge(w, r, strings.TrimSuffix(p, "/purge"))
			return
		}
		if strings.Contains(p, "/roles/") {
			parts := strings.SplitN(p, "/roles/", 2)
			a.tenantRoleDetail(w, r, parts[0], parts[1])
			return
		}
		if strings.HasSuffix(p, "/members/new-account") {
			a.tenantCreateMemberAccount(w, r, strings.TrimSuffix(p, "/members/new-account"))
			return
		}
		if strings.HasSuffix(p, "/my-role-summary") {
			a.tenantMyRoleSummary(w, r, strings.TrimSuffix(p, "/my-role-summary"))
			return
		}
		if strings.Contains(p, "/members/") && strings.HasSuffix(p, "/password") {
			parts := strings.SplitN(strings.TrimSuffix(p, "/password"), "/members/", 2)
			a.tenantResetMemberPassword(w, r, parts[0], parts[1])
			return
		}
		if strings.Contains(p, "/members/") {
			parts := strings.SplitN(p, "/members/", 2)
			a.tenantMemberDetail(w, r, parts[0], parts[1])
			return
		}
		if strings.HasSuffix(p, "/departments") {
			a.tenantDepartments(w, r, strings.TrimSuffix(p, "/departments"))
			return
		}
		if strings.HasSuffix(p, "/members") {
			a.tenantMembers(w, r, strings.TrimSuffix(p, "/members"))
			return
		}
		if strings.HasSuffix(p, "/roles") {
			a.tenantRoles(w, r, strings.TrimSuffix(p, "/roles"))
			return
		}
		if !strings.Contains(p, "/") {
			a.tenantOrganizationDetail(w, r, p)
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("/api/v1/departments/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/departments/"), "/")
		if strings.HasSuffix(p, "/move") {
			if r.Method != http.MethodPost {
				managementError(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			r.Method = http.MethodPatch
			a.tenantDepartmentDetail(w, r, strings.TrimSuffix(p, "/move"), false)
			return
		}
		if strings.HasSuffix(p, "/restore") {
			a.tenantDepartmentDetail(w, r, strings.TrimSuffix(p, "/restore"), true)
			return
		}
		a.tenantDepartmentDetail(w, r, p, false)
	})
	mux.HandleFunc("/api/v1/canteens/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/canteens/"), "/")
		if strings.HasSuffix(p, "/operations") {
			a.canteenOperations(w, r, strings.TrimSuffix(p, "/operations"))
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("/api/v1/devices", a.devices)
	mux.HandleFunc("/api/v1/sessions", a.sessions)
	mux.HandleFunc("/api/v1/sessions/", a.closeSession)
	mux.HandleFunc("/api/v1/audits", a.audits)
	mux.HandleFunc("/api/v1/ssh-host-trust/confirm", a.confirmSSHHostTrust)
	mux.HandleFunc("/api/v1/ssh-host-trust/sessions/", func(w http.ResponseWriter, r *http.Request) {
		a.sshHostTrustSession(w, r, strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/ssh-host-trust/sessions/"), "/"))
	})
	mux.HandleFunc("/api/v1/devices/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/devices/"), "/")
		if strings.HasSuffix(p, "/ssh-host-trust") {
			a.sshHostTrustSettings(w, r, strings.TrimSuffix(p, "/ssh-host-trust"), false)
			return
		}
		if strings.HasSuffix(p, "/name") {
			if r.Method != http.MethodPut {
				managementError(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			a.renameFixedDevice(w, r, strings.TrimSuffix(p, "/name"))
			return
		}
		if strings.HasSuffix(p, "/unfix") {
			if r.Method != http.MethodPost {
				managementError(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			a.unfixDevice(w, r, strings.TrimSuffix(p, "/unfix"))
			return
		}
		if strings.HasSuffix(p, "/fix") {
			if r.Method != http.MethodPost {
				managementError(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			a.fixDevice(w, r, strings.TrimSuffix(p, "/fix"))
			return
		}
		if strings.HasSuffix(p, "/ssh-settings") {
			a.deviceSSHSettings(w, r, strings.TrimSuffix(p, "/ssh-settings"))
			return
		}
		if strings.HasSuffix(p, "/service-settings") {
			a.deviceServiceSettings(w, r, strings.TrimSuffix(p, "/service-settings"))
			return
		}
		if strings.HasSuffix(p, "/web-settings") {
			a.deviceWebSettings(w, r, strings.TrimSuffix(p, "/web-settings"))
			return
		}
		if r.Method == http.MethodPut {
			a.updateDeviceMetadata(w, r, p)
			return
		}
		if r.Method != http.MethodGet {
			managementError(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		a.deviceDetail(w, r)
	})
	mux.HandleFunc("/api/v1/scans", a.scans)
	mux.HandleFunc("/api/v1/scans/{id}/results", func(w http.ResponseWriter, r *http.Request) {
		a.scanResults(w, r, r.PathValue("id"))
	})
	mux.HandleFunc("/api/v1/gateways/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/gateways/"), "/")
		if r.Method == http.MethodDelete && !strings.Contains(p, "/") {
			a.platformGatewayTrash(w, r, p)
			return
		}
		if strings.HasSuffix(p, "/ssh-host-trust") {
			a.sshHostTrustSettings(w, r, strings.TrimSuffix(p, "/ssh-host-trust"), true)
			return
		}
		// The former browser-managed TCP tunnel is intentionally gone. Keep an
		// explicit 404 here so stale callers cannot mistake this for a usable
		// transport endpoint.
		if strings.HasSuffix(p, "/tunnel") {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(p, "/trash") {
			a.tenantGatewayTrash(w, r, strings.TrimSuffix(p, "/trash"))
			return
		}
		if strings.HasSuffix(p, "/restore") {
			a.tenantGatewayRestore(w, r, strings.TrimSuffix(p, "/restore"))
			return
		}
		if strings.HasSuffix(p, "/purge") {
			a.tenantGatewayPurge(w, r, strings.TrimSuffix(p, "/purge"))
			return
		}
		if strings.HasSuffix(p, "/self-ssh") {
			a.gatewaySelfSSH(w, r, strings.TrimSuffix(p, "/self-ssh"))
			return
		}
		if strings.HasSuffix(p, "/ssh-settings") {
			a.gatewaySSHSettings(w, r, strings.TrimSuffix(p, "/ssh-settings"))
			return
		}
		if strings.HasSuffix(p, "/temporary-sessions") {
			a.temporarySession(w, r, strings.TrimSuffix(p, "/temporary-sessions"))
			return
		}
		if strings.HasSuffix(p, "/diagnostics") {
			a.diagnoseGateway(w, r, strings.TrimSuffix(p, "/diagnostics"))
			return
		}
		if strings.HasSuffix(p, "/name") && r.Method == http.MethodPut {
			a.gatewayName(w, r, strings.TrimSuffix(p, "/name"))
			return
		}
		if !a.auth(w, r) {
			return
		}
		if strings.HasSuffix(p, "/bind") && r.Method == http.MethodPost {
			if a.db == nil {
				managementError(w, "数据库不可用", http.StatusServiceUnavailable)
				return
			}
			id := strings.TrimSuffix(p, "/bind")
			var b bindRequest
			if json.NewDecoder(r.Body).Decode(&b) != nil {
				managementError(w, "invalid json", 400)
				return
			}
			var targetOrg, existingOrg string
			if err := a.db.QueryRowContext(r.Context(), `SELECT school_id::text FROM canteens WHERE id=$1::uuid AND deleted_at IS NULL AND state='active'`, b.CanteenID).Scan(&targetOrg); err != nil {
				managementError(w, "target department is unavailable", 400)
				return
			}
			allowed, err := a.tenantOperationAllowed(r.Context(), principal(r).UserID, targetOrg, b.CanteenID, "gateway.bind")
			if err != nil {
				managementError(w, "tenant authorization unavailable", 503)
				return
			}
			if !allowed {
				managementError(w, "gateway binding access denied", 403)
				return
			}
			err = a.db.QueryRowContext(r.Context(), `SELECT COALESCE(c.school_id::text,'') FROM gateways g LEFT JOIN canteens c ON c.id=g.canteen_id WHERE g.gateway_id=$1`, id).Scan(&existingOrg)
			if errors.Is(err, sql.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			if err != nil {
				managementQueryError(w, err)
				return
			}
			var platform bool
			if err := a.db.QueryRowContext(r.Context(), `SELECT platform_admin AND NOT disabled AND deleted_at IS NULL FROM users WHERE id::text=$1`, principal(r).UserID).Scan(&platform); err != nil {
				managementQueryError(w, err)
				return
			}
			if existingOrg != "" && existingOrg != targetOrg && !platform {
				managementError(w, "only a platform administrator may move a physical registry between organizations", 403)
				return
			}
			g, e := a.bind(r.Context(), id, b)
			if errors.Is(e, sql.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			if e != nil {
				gatewayMutationError(w, e)
				return
			}
			jsonOut(w, g)
			return
		}
		if strings.HasSuffix(p, "/settings") && r.Method == http.MethodPut {
			id := strings.TrimSuffix(p, "/settings")
			var body gatewaySettingsRequest
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				managementError(w, "invalid json", http.StatusBadRequest)
				return
			}
			allowed, err := a.tenantGatewayAllowed(r.Context(), principal(r).UserID, id, "gateway.bind")
			if err != nil {
				managementError(w, "tenant authorization unavailable", http.StatusServiceUnavailable)
				return
			}
			if !allowed {
				managementError(w, "gateway settings access denied", http.StatusForbidden)
				return
			}
			var targetOrg string
			if err = a.db.QueryRowContext(r.Context(), `SELECT school_id::text FROM canteens WHERE id=$1::uuid AND deleted_at IS NULL AND state='active'`, body.CanteenID).Scan(&targetOrg); err != nil {
				managementError(w, "target department is unavailable", http.StatusBadRequest)
				return
			}
			allowed, err = a.tenantOperationAllowed(r.Context(), principal(r).UserID, targetOrg, body.CanteenID, "gateway.bind")
			if err != nil {
				managementError(w, "tenant authorization unavailable", http.StatusServiceUnavailable)
				return
			}
			if !allowed {
				managementError(w, "target department access denied", http.StatusForbidden)
				return
			}
			g, err := a.updateGatewaySettings(r.Context(), id, body)
			if errors.Is(err, sql.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			if err != nil {
				gatewayMutationError(w, err)
				return
			}
			jsonOut(w, g)
			return
		}
		if strings.HasSuffix(p, "/unbind") && r.Method == http.MethodPost {
			id := strings.TrimSuffix(p, "/unbind")
			allowed, err := a.tenantGatewayAllowed(r.Context(), principal(r).UserID, id, "gateway.bind")
			if err != nil {
				managementError(w, "tenant authorization unavailable", 503)
				return
			}
			if !allowed {
				http.NotFound(w, r)
				return
			}
			g, e := a.unbind(r.Context(), id)
			if errors.Is(e, sql.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			if e != nil {
				gatewayMutationError(w, e)
				return
			}
			jsonOut(w, g)
			return
		}
		if r.Method == http.MethodGet {
			caller := principal(r)
			view, err := a.tenantGatewayAllowed(r.Context(), caller.UserID, p, "gateway.read")
			if err != nil {
				managementError(w, "tenant authorization unavailable", 503)
				return
			}
			if !view {
				http.NotFound(w, r)
				return
			}
			operate, _ := a.tenantGatewayAllowed(r.Context(), caller.UserID, p, "gateway.scan")
			g, e := a.loadGateway(r.Context(), p)
			if errors.Is(e, sql.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			if e != nil {
				managementQueryError(w, e)
				return
			}
			g.CanScan = operate && g.Status == "online" && g.CanteenID != nil
			jsonOut(w, g)
			return
		}
		managementError(w, "method not allowed", 405)
	})
	mux.HandleFunc("GET /api/v1/gateways", a.list)
	mux.HandleFunc("/api/v1/gateways/pending", a.list)
	mux.HandleFunc("GET /assets/{file}", managementAsset)
	// The proxied terminal and device TLS prompt still load these two files.
	for _, file := range []string{"auth.js", "scrollbars.css"} {
		mux.HandleFunc("GET /"+file, func(w http.ResponseWriter, r *http.Request) { serveManagementFile(w, r, "/web/"+file, false) })
	}
	return mux
}
