package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const headscaleNodeResponseLimit = 4 << 20

var headscaleReleaseVersion = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)

var headscaleHTTPClient = &http.Client{
	Timeout: 5 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

const (
	headscalePolicyWriteTimeout = 15 * time.Second
	headscaleRouteWriteTimeout  = 10 * time.Second
	headscalePolicySyncTimeout  = 40 * time.Second
)

func headscaleHTTPDoWithTimeout(req *http.Request, timeout time.Duration) (*http.Response, error) {
	client := *headscaleHTTPClient
	client.Timeout = timeout
	return client.Do(req)
}

func headscaleRequestTimedOut(err error) bool {
	var timeout interface{ Timeout() bool }
	return errors.As(err, &timeout) && timeout.Timeout()
}

type headscaleNode struct {
	OrphanToken    string   `json:"orphanToken,omitempty"`
	GatewayName    string   `json:"gatewayName,omitempty"`
	PreferredRelay string   `json:"preferredRelay,omitempty"`
	Connection     string   `json:"connection,omitempty"`
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	GivenName      string   `json:"givenName"`
	IPAddresses    []string `json:"ipAddresses"`
	Online         bool     `json:"online"`
	LastSeen       string   `json:"lastSeen"`
}

type headscaleNodeList struct {
	Nodes []headscaleNode `json:"nodes"`
}

type headscalePreAuthKey struct {
	ID        string `json:"id"`
	Key       string `json:"key"`
	Used      bool   `json:"used"`
	Reusable  bool   `json:"reusable"`
	Ephemeral bool   `json:"ephemeral"`
}

type headscaleNodeDetails struct {
	SubnetRoutes    []string `json:"subnetRoutes"`
	AvailableRoutes []string `json:"availableRoutes"`
	ApprovedRoutes  []string `json:"approvedRoutes"`
	headscaleNode
	CreatedAt string `json:"createdAt"`
	User      struct {
		ID string `json:"id"`
	} `json:"user"`
	NodeKey        string              `json:"nodeKey"`
	MachineKey     string              `json:"machineKey"`
	RegisterMethod string              `json:"registerMethod"`
	PreAuthKey     headscalePreAuthKey `json:"preAuthKey"`
}

func headscaleNodeURL(origin string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" ||
		u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(origin, "#") ||
		u.RawPath != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("invalid Headscale HTTPS origin")
	}
	u.Path = "/api/v1/node"
	return u.String(), nil
}

func readHeadscaleNodes(ctx context.Context, endpoint, key string) (headscaleNodeList, error) {
	details, err := readHeadscaleNodeDetails(ctx, endpoint, key)
	if err != nil {
		return headscaleNodeList{}, err
	}
	nodes := make([]headscaleNode, len(details))
	for i := range details {
		nodes[i] = details[i].headscaleNode
		nodes[i].OrphanToken = ""
	}
	return headscaleNodeList{Nodes: nodes}, nil
}

func readHeadscaleNodeDetails(ctx context.Context, endpoint, key string) ([]headscaleNodeDetails, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	resp, err := headscaleHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("Headscale rejected the node query")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, headscaleNodeResponseLimit+1))
	if err != nil || len(body) > headscaleNodeResponseLimit {
		return nil, errors.New("cannot read Headscale node list")
	}
	var result struct {
		Nodes []headscaleNodeDetails `json:"nodes"`
	}
	if err = json.Unmarshal(body, &result); err != nil || result.Nodes == nil {
		return nil, errors.New("invalid Headscale node list")
	}
	return result.Nodes, nil
}

func readHeadscaleVersion(ctx context.Context, origin string) (string, string) {
	const unknown = "unknown"
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(origin, "/")+"/version", nil)
	if err != nil {
		return "", unknown
	}
	req.Header.Set("Accept", "application/json")
	resp, err := headscaleHTTPClient.Do(req)
	if err != nil {
		return "", unknown
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", unknown
	}
	const limit = 4096
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit {
		return "", unknown
	}
	var result struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", unknown
	}
	parts := headscaleReleaseVersion.FindStringSubmatch(result.Version)
	if parts == nil {
		return "", unknown
	}
	major, majorErr := strconv.ParseUint(parts[1], 10, 64)
	minor, minorErr := strconv.ParseUint(parts[2], 10, 64)
	patch, patchErr := strconv.ParseUint(parts[3], 10, 64)
	if majorErr != nil || minorErr != nil || patchErr != nil {
		return "", unknown
	}
	if major == 0 && (minor < 29 || minor == 29 && patch < 8) {
		return result.Version, "below_minimum"
	}
	return result.Version, "meets_minimum"
}

func (a *app) adminHeadscaleStatus(w http.ResponseWriter, r *http.Request) {
	a.adminHeadscale(w, r, false)
}

func (a *app) adminHeadscaleNodes(w http.ResponseWriter, r *http.Request) {
	a.adminHeadscale(w, r, true)
}

func (a *app) adminHeadscale(w http.ResponseWriter, r *http.Request, includeNodes bool) {
	w.Header().Set("Cache-Control", "no-store")
	if !a.requireAdmin(w, r) {
		return
	}
	if includeNodes && r.Method == http.MethodDelete {
		a.deleteOrphanNode(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	origin := strings.TrimSpace(os.Getenv("HEADSCALE_URL"))
	key := strings.TrimSpace(os.Getenv("HEADSCALE_API_KEY"))
	if origin == "" && key == "" {
		if includeNodes {
			http.Error(w, "Headscale is not configured", http.StatusServiceUnavailable)
			return
		}
		jsonOut(w, map[string]any{"configured": false, "connected": false, "compatibility": "unknown"})
		return
	}
	endpoint, err := headscaleNodeURL(origin)
	if err != nil || key == "" || strings.ContainsAny(key, " \t\r\n") {
		http.Error(w, "invalid Headscale configuration", http.StatusServiceUnavailable)
		return
	}
	details, err := readHeadscaleNodeDetails(r.Context(), endpoint, key)
	if err != nil {
		if includeNodes {
			http.Error(w, "Headscale node query failed", http.StatusBadGateway)
			return
		}
		jsonOut(w, map[string]any{"configured": true, "connected": false, "compatibility": "unknown"})
		return
	}
	if includeNodes {
		origin = strings.TrimSuffix(origin, "/")
		nodes := headscaleNodeList{Nodes: make([]headscaleNode, len(details))}
		tokens := a.orphanTokens(r.Context(), origin, details)
		for i, n := range details {
			nodes.Nodes[i] = n.headscaleNode
			nodes.Nodes[i].OrphanToken = tokens[n.ID]
		}
		a.annotateHeadscaleNodes(r.Context(), origin, nodes.Nodes)
		jsonOut(w, nodes)
		return
	}
	version, compatibility := readHeadscaleVersion(r.Context(), origin)
	jsonOut(w, map[string]any{"configured": true, "connected": true, "managementVersion": serverVersion, "storage": managementStorage(), "version": version, "compatibility": compatibility})
}
