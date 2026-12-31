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
	"log"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type headscaleEnrollment struct {
	access           *headscaleGatewayAccess
	Type             string                     `json:"type"`
	HeadscaleURL     string                     `json:"headscaleUrl,omitempty"`
	HeadscaleAuthKey string                     `json:"headscaleAuthKey,omitempty"`
	HeadscaleNodeKey string                     `json:"headscaleNodeKey,omitempty"`
	MeshSources      []netip.Addr               `json:"meshSources,omitempty"`
	ViaUDP           []netip.AddrPort           `json:"viaUdp,omitempty"`
	ViaRoutes        []netip.Prefix             `json:"viaRoutes"`
	LocalTCPForwards []headscaleLocalTCPForward `json:"localTcpForwards,omitempty"`
}

func createHeadscaleEnrollmentKey(ctx context.Context, origin, apiKey string, user uint64, expiry time.Time) (headscalePreAuthKey, error) {
	body, err := json.Marshal(struct {
		User       string    `json:"user"`
		Expiration time.Time `json:"expiration"`
	}{strconv.FormatUint(user, 10), expiry})
	if err != nil {
		return headscalePreAuthKey{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/v1/preauthkey", bytes.NewReader(body))
	if err != nil {
		return headscalePreAuthKey{}, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := headscaleHTTPClient.Do(req)
	if err != nil {
		return headscalePreAuthKey{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return headscalePreAuthKey{}, errors.New("Headscale rejected creation of an enrollment key")
	}
	var result struct {
		PreAuthKey headscalePreAuthKey `json:"preAuthKey"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16385))
	if err != nil || len(data) > 16384 || json.Unmarshal(data, &result) != nil {
		return headscalePreAuthKey{}, errors.New("invalid Headscale enrollment response")
	}
	key := result.PreAuthKey
	id, err := strconv.ParseUint(key.ID, 10, 64)
	if err != nil || id == 0 || key.Key == "" || strings.ContainsAny(key.Key, " \t\r\n") || key.Used || key.Reusable || key.Ephemeral {
		return headscalePreAuthKey{}, errors.New("invalid Headscale enrollment key")
	}
	return key, nil
}

func verifyHeadscaleEnrollmentPolicy(ctx context.Context, origin, apiKey, fingerprint string) error {
	expected, err := hex.DecodeString(fingerprint)
	if err != nil || len(expected) != sha256.Size {
		return errors.New("Headscale enrollment policy fingerprint is missing or invalid")
	}
	policy, err := readHeadscaleClientPolicy(ctx, origin, apiKey, nil)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(policy)
	var compact bytes.Buffer
	if !bytes.Equal(expected, hash[:]) || json.Compact(&compact, policy) != nil ||
		compact.String() != `{"acls":[]}` {
		return errors.New("Headscale policy does not match the isolated enrollment policy")
	}
	return nil
}

var gatewayHeadscaleMachineKey = regexp.MustCompile(`^mkey:[a-f0-9]{64}$`)

type gatewayEnrollmentIdentity struct {
	machineKey           string
	localNodeKey         string
	localIdentityChecked bool
}

func (a *app) enrollHeadscale(ctx context.Context, gatewayID string, mayIssue bool, reportedNodeKey, requestedOrigin string, identities ...gatewayEnrollmentIdentity) (headscaleEnrollment, error) {
	result := headscaleEnrollment{Type: "HEADSCALE_ENROLLMENT"}
	if !headscaleEnrollmentEnabled() {
		return result, nil
	}
	origin := strings.TrimSpace(os.Getenv("HEADSCALE_URL"))
	apiKey := strings.TrimSpace(os.Getenv("HEADSCALE_API_KEY"))
	user, userErr := strconv.ParseUint(strings.TrimSpace(os.Getenv("HEADSCALE_ENROLL_USER_ID")), 10, 64)
	endpoint, urlErr := headscaleNodeURL(origin)
	if a.db == nil || userErr != nil || user == 0 || urlErr != nil || apiKey == "" || strings.ContainsAny(apiKey, " \t\r\n") {
		return result, errors.New("configuration is incomplete")
	}

	origin = strings.TrimSuffix(origin, "/")
	if requestedOrigin != origin {
		return result, errors.New("gateway origin differs from the configured origin")
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	// Multiple agents can register concurrently, but an organization cannot
	// be retired between checking membership and issuing a key.
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock_shared($1)", tenantStructureLock); err != nil {
		return result, err
	}
	var identity gatewayEnrollmentIdentity
	if len(identities) != 0 && gatewayHeadscaleMachineKey.MatchString(identities[0].machineKey) {
		identity = identities[0]
	}
	var gatewayDBID string
	err = tx.QueryRowContext(ctx, `SELECT id::text FROM gateways WHERE gateway_id=$1
        AND deleted_at IS NULL AND status='online' AND EXISTS (
 SELECT 1 FROM canteens c JOIN schools s ON s.id=c.school_id
 WHERE c.id=gateways.canteen_id AND `+activeDepartmentSQL+`
 AND s.deleted_at IS NULL AND s.suspended_at IS NULL) FOR UPDATE`, gatewayID).Scan(&gatewayDBID)
	if errors.Is(err, sql.ErrNoRows) {
		return result, nil
	}
	if err != nil {
		return result, err
	}

	var keyID, nodeID, machineKey, issuerMachine, sourceKeyID, recoveryNodeID string
	var unexpired bool
	var orphan *headscaleNodeDetails
	err = tx.QueryRowContext(ctx, `SELECT preauth_key_id, COALESCE(node_id,''), COALESCE(machine_key,''),
        COALESCE(issuer_machine_key,''), COALESCE(recovery_source_key_id,''), COALESCE(recovery_node_id,''),
        preauth_expires_at > now() FROM gateway_headscale_nodes WHERE gateway_db_id=$1::uuid AND origin=$2`,
		gatewayDBID, origin).Scan(&keyID, &nodeID, &machineKey, &issuerMachine, &sourceKeyID, &recoveryNodeID, &unexpired)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	if nodeID != "" {
		if reportedNodeKey == "" {
			return result, nil
		}
		if err := tx.Commit(); err != nil {
			return result, err
		}
		nodes, err := readHeadscaleNodeDetails(ctx, endpoint, apiKey)
		if err != nil {
			return result, err
		}
		for _, node := range nodes {
			if node.ID == nodeID && node.MachineKey == machineKey && node.matchesReportedKey(reportedNodeKey) {
				if !headscaleClientPolicyEnabled() {
					return headscaleEnrollment{Type: "HEADSCALE_REGISTERED", HeadscaleURL: origin, HeadscaleNodeKey: reportedNodeKey}, nil
				}
				// A cold control plane has no verified decision yet. Prepare listeners
				// without extending the previous lease or sending a false revoke.
				a.mu.RLock()
				pending := a.headscaleAccessSnapshot == nil && headscaleUserspaceEnabled()
				a.mu.RUnlock()
				if pending {
					// Allow the authenticated agent to report listener readiness.
					// No access lease is issued until policy readback succeeds.
					return headscaleEnrollment{Type: "HEADSCALE_PREPARING", HeadscaleURL: origin, HeadscaleNodeKey: reportedNodeKey}, nil
				}
				access := a.headscaleGatewayAccess(ctx, gatewayID, nodes)
				result = headscaleEnrollment{Type: "HEADSCALE_ACCESS_REVOKED", HeadscaleURL: origin, HeadscaleNodeKey: reportedNodeKey}
				if access != nil {
					result.Type = "HEADSCALE_ACCESS"
					result.access = access
					result.LocalTCPForwards = access.tcp
					result.MeshSources = access.mesh
				}
				if headscaleLANEnabled() {
					routes, routeErr := a.gatewayViaRoutes(ctx, origin, apiKey, gatewayDBID, node)
					if routeErr != nil {
						log.Printf("4via6: %s: %v", gatewayID, routeErr)
						// Do not turn a failed route read into an explicit empty
						// configuration. The prior lease still expires on its own.
						if access != nil {
							return headscaleEnrollment{}, routeErr
						}
					} else if access != nil {
						result.ViaRoutes = routes
						result.ViaUDP = access.udp
					}
				}
				return result, nil
			}
		}
		return result, nil
	}
	if keyID != "" {
		nodes, err := readHeadscaleNodeDetails(ctx, endpoint, apiKey)
		if err != nil {
			return result, err
		}
		node, err := enrolledHeadscaleNode(nodes, keyID)
		if err != nil {
			return result, err
		}
		if node == nil && sourceKeyID != "" {
			node, err = enrolledHeadscaleNode(nodes, sourceKeyID)
			if err != nil {
				return result, err
			}
		}
		if node != nil && node.matchesReportedKey(reportedNodeKey) {
			if (issuerMachine != "" && node.MachineKey != issuerMachine) ||
				(recoveryNodeID != "" && node.ID != recoveryNodeID) {
				return result, nil
			}
			if node.PreAuthKey.ID != keyID {
				if err := expireGatewayEnrollmentKey(ctx, origin, apiKey, keyID); err != nil {
					return result, err
				}
			}
			_, err = tx.ExecContext(ctx, `UPDATE gateway_headscale_nodes SET node_id=$3,machine_key=$4,
                recovery_source_key_id=NULL,recovery_node_id=NULL
                WHERE gateway_db_id=$1::uuid AND origin=$2`, gatewayDBID, origin, node.ID, node.MachineKey)
			if err != nil {
				return result, err
			}
			if err := tx.Commit(); err != nil {
				return result, err
			}
			log.Printf("headscale enrollment: gateway %s node binding verified", gatewayID)
			a.wakeHeadscaleClientPolicy()
			a.scheduleHeadscaleRefresh(gatewayID)
			return result, nil
		}
		if unexpired || reportedNodeKey != "" || (node == nil && recoveryNodeID != "") {
			return result, nil
		}
		if node != nil {
			if issuerMachine == "" || issuerMachine != identity.machineKey || issuerMachine != node.MachineKey ||
				!identity.localIdentityChecked || identity.localNodeKey != "" || !recoverableGatewayNode(node, user, recoveryNodeID) {
				return result, nil
			}
			orphan = node
		} else if issuerMachine != "" {
			// A missing key association is insufficient to replace the record
			// when Headscale still reports a node for the recorded machine.
			for _, node := range nodes {
				if node.MachineKey == issuerMachine {
					return result, nil
				}
			}
		}
	}
	if !mayIssue {
		return result, nil
	}
	if err := a.verifyManagedHeadscalePolicy(ctx, origin, apiKey); err != nil {
		return result, err
	}
	if orphan != nil {
		verified, err := verifyGatewayEnrollmentRecovery(ctx, tx, origin, endpoint, apiKey, keyID, user, recoveryNodeID, orphan)
		if err != nil || !verified {
			return result, err
		}
		sourceKeyID, recoveryNodeID = orphan.PreAuthKey.ID, orphan.ID
	}
	expiry := time.Now().UTC().Add(3 * time.Minute).Truncate(time.Second)
	key, err := createHeadscaleEnrollmentKey(ctx, origin, apiKey, user, expiry)
	if err != nil {
		return result, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO gateway_headscale_nodes(gateway_db_id,origin,preauth_key_id,preauth_expires_at,
        issuer_machine_key,recovery_source_key_id,recovery_node_id)
        VALUES ($1::uuid,$2,$3,$4,NULLIF($5,''),NULLIF($6,''),NULLIF($7,'')) ON CONFLICT (gateway_db_id,origin) DO UPDATE
        SET preauth_key_id=EXCLUDED.preauth_key_id,preauth_expires_at=EXCLUDED.preauth_expires_at,
            issuer_machine_key=EXCLUDED.issuer_machine_key,recovery_source_key_id=EXCLUDED.recovery_source_key_id,
            recovery_node_id=EXCLUDED.recovery_node_id`, gatewayDBID, origin, key.ID, expiry, identity.machineKey, sourceKeyID, recoveryNodeID)
	if err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	result.HeadscaleURL = origin
	result.HeadscaleAuthKey = key.Key
	return result, nil
}

func recoverableGatewayNode(node *headscaleNodeDetails, user uint64, recoveryNodeID string) bool {
	id, idErr := strconv.ParseUint(node.ID, 10, 64)
	seen, seenErr := time.Parse(time.RFC3339Nano, node.LastSeen)
	created, createdErr := time.Parse(time.RFC3339Nano, node.CreatedAt)
	// A recorded recovery can advance LastSeen by reauthenticating the same
	// node even if the registration response is lost again.
	activityOK := recoveryNodeID == "" && seenErr == nil && createdErr == nil &&
		!seen.IsZero() && !created.IsZero() && !seen.After(created)
	return idErr == nil && id > 0 && (activityOK || recoveryNodeID == node.ID) &&
		node.User.ID == strconv.FormatUint(user, 10) &&
		!node.Online && node.PreAuthKey.Used && !node.PreAuthKey.Reusable && !node.PreAuthKey.Ephemeral
}

func verifyGatewayEnrollmentRecovery(ctx context.Context, tx *sql.Tx, origin, endpoint, apiKey, keyID string, user uint64, recoveryNodeID string, candidate *headscaleNodeDetails) (bool, error) {
	// Hold writes to both binding tables through issuance. Headscale will
	// accept the replacement key in place for the same authenticated machine.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE gateway_headscale_nodes, headscale_client_enrollments IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return false, err
	}
	var bound bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
        SELECT 1 FROM gateway_headscale_nodes WHERE origin=$1 AND
        (node_id=$2 OR machine_key=$3 OR (issuer_machine_key=$3 AND preauth_key_id<>$4))
        UNION ALL SELECT 1 FROM headscale_client_enrollments WHERE origin=$1
        AND (node_id=$2 OR machine_key=$3 OR preauth_key_id IN ($4,$5))
    )`, origin, candidate.ID, candidate.MachineKey, keyID, candidate.PreAuthKey.ID).Scan(&bound)
	if err != nil || bound {
		return false, err
	}
	if err := expireGatewayEnrollmentKey(ctx, origin, apiKey, keyID); err != nil {
		return false, err
	}
	nodes, err := readHeadscaleNodeDetails(ctx, endpoint, apiKey)
	if err != nil {
		return false, err
	}
	node, err := enrolledHeadscaleNode(nodes, candidate.PreAuthKey.ID)
	if err != nil || node == nil || node.ID != candidate.ID || node.MachineKey != candidate.MachineKey ||
		node.NodeKey != candidate.NodeKey || !recoverableGatewayNode(node, user, recoveryNodeID) {
		return false, err
	}
	return true, nil
}

func expireGatewayEnrollmentKey(ctx context.Context, origin, apiKey, keyID string) error {
	body, err := json.Marshal(struct {
		ID string `json:"id"`
	}{keyID})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/v1/preauthkey/expire", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := headscaleHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("Headscale did not confirm expiration of the old gateway enrollment key")
	}
	return nil
}

func headscaleEnrollmentEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("HEADSCALE_ENROLL_ENABLED")), "true")
}

func enrolledHeadscaleNode(nodes []headscaleNodeDetails, keyID string) (*headscaleNodeDetails, error) {
	var matched *headscaleNodeDetails
	for i := range nodes {
		node := &nodes[i]
		if node.PreAuthKey.ID != keyID {
			continue
		}
		if matched != nil || node.ID == "" || node.MachineKey == "" || node.NodeKey == "" || node.RegisterMethod != "REGISTER_METHOD_AUTH_KEY" {
			return nil, errors.New("ambiguous or invalid Headscale enrollment")
		}
		matched = node
	}
	return matched, nil
}

func (node headscaleNodeDetails) matchesReportedKey(key string) bool {
	return key != "" && node.NodeKey == key
}

// Only the verified node for this gateway may advertise its assigned site.
func (a *app) gatewayViaRoutes(ctx context.Context, origin, key, gateway string, node headscaleNodeDetails) ([]netip.Prefix, error) {
	// Serialize route publication with withdrawal, including organization trash.
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Enrollment released its lock before reading Headscale. Recheck the tenant
	// under the same shared lock so a queued approval cannot undo a suspension.
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock_shared($1)", tenantStructureLock); err != nil {
		return nil, err
	}
	// A missing binding must not alter approvals. A bound gateway with
	// no configured subnets must explicitly withdraw its old routes.
	rows, err := tx.QueryContext(ctx, `SELECT n.via_site,COALESCE(x.cidr::text,'')
 FROM gateway_headscale_nodes n JOIN gateways g ON g.id=n.gateway_db_id
 JOIN canteens c ON c.id=g.canteen_id JOIN schools s ON s.id=c.school_id
 LEFT JOIN gateway_allowed_networks x ON x.gateway_id=g.id
 WHERE g.deleted_at IS NULL AND `+activeDepartmentSQL+`
 AND s.deleted_at IS NULL AND s.suspended_at IS NULL
 AND n.gateway_db_id=$1 AND n.origin=$2 AND n.node_id=$3 AND n.machine_key=$4
 ORDER BY x.cidr FOR SHARE OF g,n`, gateway, origin, node.ID, node.MachineKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var routes []netip.Prefix
	var site int
	for rows.Next() {
		var cidr string
		if err = rows.Scan(&site, &cidr); err != nil {
			return nil, err
		}
		p, e := netip.ParsePrefix(cidr)
		if e != nil {
			continue
		}
		if v := viaPrefix(site, p); v.IsValid() {
			routes = append(routes, v)
		}
	}
	if rows.Err() != nil {
		return nil, rows.Err()
	}
	if site == 0 {
		return nil, nil
	}
	// Preserve unrelated approvals. Withdraw obsolete 4via6 routes, never approve an unsolicited subnet.
	approved, err := withoutGatewayVia6Routes(node.ApprovedRoutes)
	if err != nil {
		return nil, err
	}
	for _, p := range routes {
		if slices.Contains(node.AvailableRoutes, p.String()) || slices.Contains(node.ApprovedRoutes, p.String()) {
			approved = append(approved, p.String())
		}
	}
	slices.Sort(approved)
	slices.Sort(node.ApprovedRoutes)
	if !slices.Equal(approved, node.ApprovedRoutes) {
		cfg := headscaleClientConfig{origin: origin, apiKey: key}
		if err = cfg.approveRoutes(ctx, node.ID, node.MachineKey, approved); err != nil {
			return nil, err
		}
		a.wakeHeadscaleClientPolicy()
	}
	return routes, nil
}
