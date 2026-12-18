package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

func headscaleGatewayDisplayName(name, id, school, department string) string {
	if name = strings.TrimSpace(name); name != "" && name != id {
		return name
	}
	var parts []string
	for _, part := range []string{school, department} {
		if part = strings.TrimSpace(part); part != "" {
			parts = append(parts, part)
		}
	}
	if len(parts) != 0 {
		return strings.Join(parts, " / ")
	}
	return id
}

type managementPeer struct {
	ID        string
	Relay     string
	CurAddr   string
	PeerRelay string
	Active    bool
}

func (peer managementPeer) path() string {
	switch {
	case !peer.Active:
		return "idle"
	case peer.CurAddr != "":
		return "direct"
	case peer.PeerRelay != "":
		return "peer"
	case peer.Relay != "":
		return "derp"
	}
	return ""
}

// Read tailscaled's own path selection. Never send raw peers, endpoints or keys to the browser.
func managementPeers(ctx context.Context, socket, selfID string) map[string]managementPeer {
	if socket == "" || selfID == "" {
		return nil
	}
	client := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://local-tailscaled.sock/localapi/v0/status", nil)
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var status struct {
		BackendState string
		Self         managementPeer
		Peer         map[string]managementPeer
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&status) != nil || status.BackendState != "Running" || status.Self.ID != selfID {
		return nil
	}
	peers := map[string]managementPeer{selfID: status.Self}
	for _, p := range status.Peer {
		peers[p.ID] = p
	}
	return peers
}

// NodeStore is local to the co-deployed control server. Never proxy its raw
// response (which also includes keys and endpoints) or follow redirects.
type relayReport struct {
	IPv4     string
	Hostinfo struct{ NetInfo struct{ PreferredDERP int } }
}

func localRelayReports(ctx context.Context, url string) map[string]relayReport {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")
	resp, err := headscaleHTTPClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var reports map[string]relayReport
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&reports) != nil {
		return nil
	}
	return reports
}

func (r relayReport) name(node headscaleNode, regions map[int]string) string {
	id := r.Hostinfo.NetInfo.PreferredDERP
	if id <= 0 || r.IPv4 == "" || !slices.Contains(node.IPAddresses, r.IPv4) {
		return ""
	}
	if name := regions[id]; name != "" {
		return name
	}
	return "区域 " + strconv.Itoa(id)
}

func (a *app) annotateHeadscaleNodes(ctx context.Context, origin string, nodes []headscaleNode) {
	names := map[string]string{}
	if a.db != nil {
		rows, err := a.db.QueryContext(ctx, `SELECT n.node_id,COALESCE(g.name,''),g.gateway_id,COALESCE(s.name,''),COALESCE(c.name,'') FROM gateway_headscale_nodes n JOIN gateways g ON g.id=n.gateway_db_id LEFT JOIN canteens c ON c.id=g.canteen_id LEFT JOIN schools s ON s.id=c.school_id WHERE n.origin=$1 AND n.node_id IS NOT NULL AND g.deleted_at IS NULL`, origin)
		if err == nil {
			for rows.Next() {
				var id, name, gateway, school, department string
				if rows.Scan(&id, &name, &gateway, &school, &department) == nil {
					names[id] = headscaleGatewayDisplayName(name, gateway, school, department)
				}
			}
			rows.Close()
		}
	}
	self := browserAutoNode()
	peers := managementPeers(ctx, os.Getenv("HEADSCALE_BROWSER_SOCKET"), self)
	reports := localRelayReports(ctx, "http://127.0.0.1:9090/debug/nodestore")
	regions := map[int]string{}
	relays := map[string]string{}
	if path := os.Getenv("HEADSCALE_DERP_MAP_PATH"); path != "" {
		if state, err := readDERPMap(path); err == nil {
			for _, r := range state.Active {
				regions[r.ID] = r.Name
				relays[r.Code] = r.Name
			}
		}
	}
	if builtin := derpBuiltin(); builtin != nil {
		regions[builtin.ID] = "内置中继"
		relays[builtin.Code] = "内置中继"
	}
	for i := range nodes {
		n := &nodes[i]
		n.GatewayName = names[n.ID]
		n.Connection = ""
		n.PreferredRelay = ""
		if !n.Online {
			continue
		}
		if n.ID == self && self != "" {
			n.Connection = "self"
		} else if peers == nil {
			n.Connection = "unavailable"
		} else {
			n.Connection = "unrelated"
		}
		n.PreferredRelay = reports[n.ID].name(*n, regions)
		if p, ok := peers[n.ID]; ok {
			if n.ID != self {
				n.Connection = p.path()
				if n.Connection == "" {
					n.Connection = "unavailable"
				}
			}
			if n.PreferredRelay != "" {
				continue
			}
			n.PreferredRelay = relays[p.Relay]
			if n.PreferredRelay == "" {
				n.PreferredRelay = p.Relay
			}
		}
	}
}
