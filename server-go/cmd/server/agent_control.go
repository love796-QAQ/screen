package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
)

func (a *app) ws(w http.ResponseWriter, r *http.Request) {
	// Native Agents do not send a browser Origin header. Reject browser-originated connection attempts before authentication.
	u := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" }}
	c, e := u.Upgrade(w, r, nil)
	if e != nil {
		return
	}
	defer c.Close()
	c.SetReadLimit(2 << 20)
	var id string
	var pending *registerMessage
	var pendingNonce string
	var pendingUntil time.Time
	var lastEnrollment time.Time
	enrollmentInFlight := make(chan struct{}, 1)
	var enrollmentRetry bool // accessed only by the single in-flight enrollment

	ac := &agentConn{ws: c}
	defer func() {
		if id != "" {
			wasCurrent := false
			a.mu.Lock()
			if cur := a.conns[id]; cur == ac {
				delete(a.conns, id)
				wasCurrent = true
			}
			a.mu.Unlock()
			if wasCurrent {
				a.markOffline(context.Background(), id)
				a.wakeHeadscaleClientPolicy()
			}

		}
	}()
	for {
		kind, payload, readErr := c.ReadMessage()
		if readErr != nil {
			return
		}
		if kind != websocket.TextMessage {
			return
		}
		// Decode control fields without materializing scan results as map[string]any.
		var msg struct {
			UpdateResult                                                               string
			Type, TaskID                                                               string
			MayIssue, HeadscaleLocalIdentityChecked, HeadscaleUserspace                bool
			HeadscaleMachineKey, HeadscaleLocalNodeKey, HeadscaleNodeKey, HeadscaleURL string
			HeadscaleLANPrepareID, HeadscaleLANLocalIPv4                               string
		}
		if json.Unmarshal(payload, &msg) != nil {
			return
		}
		if id != "" && (msg.Type == "AGENT_UPDATE_STATUS" || msg.Type == "HEARTBEAT") && msg.UpdateResult != "" {
			a.mu.Lock()
			ac.updateResult = msg.UpdateResult
			a.mu.Unlock()
		}
		switch msg.Type {
		case "REGISTER":
			if id != "" {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: "gateway is already authenticated"})
				return
			}
			var m registerMessage
			if e = json.Unmarshal(payload, &m); e != nil {
				return
			}
			if m.GatewayID == "" || m.PublicKey == "" {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: "gatewayId and publicKey are required"})
				return
			}
			if _, x := decodeGatewayPublicKey(m.PublicKey); x != nil {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: x.Error()})
				return
			}
			nonceBytes := make([]byte, 32)
			if _, x := rand.Read(nonceBytes); x != nil {
				return
			}
			pending = &m
			pendingNonce = base64.RawURLEncoding.EncodeToString(nonceBytes)
			pendingUntil = time.Now().Add(30 * time.Second)
			if writeJSONAgent(ac, gatewayAuthMessage{Type: "CHALLENGE", GatewayID: m.GatewayID, Nonce: pendingNonce}) != nil {
				return
			}
		case "PROOF":
			if id != "" || pending == nil || time.Now().After(pendingUntil) {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: "registration challenge is missing or expired"})
				return
			}
			var proof gatewayAuthMessage
			if json.Unmarshal(payload, &proof) != nil || proof.GatewayID != pending.GatewayID || proof.Nonce != pendingNonce {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: "registration proof does not match challenge"})
				return
			}
			publicKey, x := decodeGatewayPublicKey(pending.PublicKey)
			if x != nil {
				return
			}
			signature, x := base64.StdEncoding.DecodeString(proof.Signature)
			if x != nil || len(signature) != ed25519.SignatureSize || !ed25519.Verify(publicKey, gatewayProofPayload(proof.GatewayID, proof.Nonce), signature) {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: "invalid gateway identity proof"})
				return
			}
			g, x := a.upsertRegister(r.Context(), *pending)
			if x != nil {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: x.Error()})
				return
			}
			id = pending.GatewayID
			ac.registeredAt = time.Now()
			ac.updateArch, ac.updateVersion, ac.updateResult = pending.UpdateArch, pending.AgentVersion, pending.UpdateResult
			pending = nil
			pendingNonce = ""
			a.mu.Lock()
			previous := a.conns[id]
			a.conns[id] = ac
			a.mu.Unlock()
			if previous != nil && previous != ac {
				_ = previous.ws.Close()
			}
			a.pushAck(id, g)
			// Registration can beat the first policy snapshot. Ask the existing
			// client to reconcile once without waiting for the heartbeat cycle.
			if headscaleUserspaceEnabled() && headscaleEnrollmentEnabled() && g.CanteenID != nil {
				a.wakeHeadscaleClientPolicy()
				a.scheduleHeadscaleRefresh(id)
			}
		case "HEADSCALE_ENROLL":
			if id == "" || !headscaleEnrollmentEnabled() || r.TLS == nil {
				continue
			}
			if time.Since(lastEnrollment) < 2*time.Second {
				a.scheduleHeadscaleRefresh(id)
				continue
			}
			select {
			case enrollmentInFlight <- struct{}{}:
				lastEnrollment = time.Now()
				go func(gatewayID string) {
					defer func() { <-enrollmentInFlight }()
					ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
					defer cancel()
					legacyInUserspaceMode := headscaleUserspaceEnabled() && !msg.HeadscaleUserspace
					if legacyInUserspaceMode && a.clearHeadscaleLAN(gatewayID, ac) {
						a.wakeHeadscaleClientPolicy()
					}
					identity := gatewayEnrollmentIdentity{machineKey: msg.HeadscaleMachineKey, localNodeKey: msg.HeadscaleLocalNodeKey, localIdentityChecked: msg.HeadscaleLocalIdentityChecked}
					result, err := a.enrollHeadscale(ctx, gatewayID, msg.MayIssue && !legacyInUserspaceMode, msg.HeadscaleNodeKey, msg.HeadscaleURL, identity)
					if err != nil {
						log.Printf("headscale enrollment: gateway %s registration request rejected", gatewayID)
						if !enrollmentRetry && ctx.Err() != context.Canceled {
							enrollmentRetry = true
							a.scheduleHeadscaleRefresh(gatewayID)
						}
						return
					}
					enrollmentRetry = false
					if result.Type == "HEADSCALE_REGISTERED" {
						writeJSONAgent(ac, result)
						return
					}
					if result.Type == "HEADSCALE_PREPARING" {
						a.prepareHeadscaleLAN(ctx, gatewayID, ac, result, msg.HeadscaleUserspace)
						a.scheduleHeadscaleRefresh(gatewayID)
						return
					}
					if result.Type == "HEADSCALE_ACCESS" || result.Type == "HEADSCALE_ACCESS_REVOKED" {
						if legacyInUserspaceMode {
							result.Type = "HEADSCALE_ACCESS_REVOKED"
							result.ViaRoutes = nil
							result.ViaUDP = nil
						}
						if !msg.HeadscaleUserspace {
							result.LocalTCPForwards = nil
							result.MeshSources = nil
						}
						if writeJSONAgent(ac, result) == nil {
							a.recordHeadscaleGatewayLease(gatewayID, ac, result)
						}
						// Ask once for an early route check after a change; normal heartbeats cover slow peers.
						routeKey := fmt.Sprint(result.ViaRoutes)
						if ac.lastViaRoutes != routeKey {
							ac.lastViaRoutes = routeKey
							if len(result.ViaRoutes) > 0 {
								a.scheduleHeadscaleRefresh(gatewayID)
							}
						}
						a.prepareHeadscaleLAN(ctx, gatewayID, ac, result, msg.HeadscaleUserspace)
					}
					if result.HeadscaleAuthKey != "" {
						if writeJSONAgent(ac, result) != nil {
							log.Printf("headscale enrollment: gateway %s key delivery failed", gatewayID)
							return
						}
						log.Printf("headscale enrollment: gateway %s short-lived key delivered", gatewayID)
						a.scheduleHeadscaleRefresh(gatewayID)
					}
				}(id)
			default:
				a.scheduleHeadscaleRefresh(id)
			}
		case "HEADSCALE_LAN_READY":
			if id == "" || r.TLS == nil || (!headscaleLANEnabled() && !headscaleUserspaceEnabled()) {
				continue
			}
			if a.confirmHeadscaleLAN(id, ac, msg.HeadscaleLANPrepareID, msg.HeadscaleLANLocalIPv4) {
				a.wakeHeadscaleClientPolicy()
				a.scheduleHeadscaleRefresh(id)
			}
		case "HEADSCALE_LAN_FAILED":
			if id != "" && r.TLS != nil && (headscaleLANEnabled() || headscaleUserspaceEnabled()) && a.clearHeadscaleLAN(id, ac) {
				a.wakeHeadscaleClientPolicy()
			}
		case "HEARTBEAT":
			if id == "" {
				_ = writeJSONAgent(ac, gatewayAuthMessage{Type: "ERROR", Error: "gateway is not authenticated"})
				return
			}
			var heartbeat heartbeatMessage
			if json.Unmarshal(payload, &heartbeat) != nil {
				return
			}
			g, x := a.heartbeat(r.Context(), id, heartbeat)
			if x != nil {
				return
			}
			a.pushAck(id, g)
		case "SCAN_RESULT":
			if id != "" {
				var m scanResultMessage
				if json.Unmarshal(payload, &m) == nil {
					a.saveScanResult(r.Context(), id, m)
				}
			}
		case "SCAN_ERROR":
			if id != "" {
				if task := msg.TaskID; task != "" && a.db != nil {
					a.failGatewayScan(r.Context(), id, task)
				}
			}
		case "DIAG_RESULT":
			if id != "" {
				var m agentMessage
				if json.Unmarshal(payload, &m) == nil && m.TaskID != "" {
					a.mu.RLock()
					waiter, ok := a.diagnostics[m.TaskID]
					a.mu.RUnlock()
					if ok && waiter.gatewayID == id {
						select {
						case waiter.result <- diagnosticResult{Host: m.Host, Port: m.Port, Type: m.DiagnosticType, Open: m.Open, DurationMS: m.DurationMS, Error: m.Error}:
						default:
						}
					}
				}
			}
		}
	}
}
