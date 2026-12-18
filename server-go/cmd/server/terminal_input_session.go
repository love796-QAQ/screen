package main

import (
	"context"
	"time"
)

type terminalInputUse struct {
	token, user, gateway string
	cancel               context.CancelFunc
}

func (a *app) beginTerminalInput(parent context.Context, p loginSession, gateway string) (context.Context, func(), bool) {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	a.mu.RLock()
	login, ok := a.operatorTokens[p.token]
	a.mu.RUnlock()
	if p.token == "" || !ok || login.UserID != p.UserID || !time.Now().Before(login.ExpiresAt) || parent.Err() != nil {
		return nil, nil, false
	}
	// Idle deadlines move with user activity. The periodic permission check
	// handles those, while this connection can never outlive the login cap.
	deadline := login.AbsoluteExpiresAt
	if deadline.IsZero() {
		deadline = login.ExpiresAt
	}
	ctx, cancel := context.WithDeadline(parent, deadline)
	use := &terminalInputUse{token: p.token, user: p.UserID, gateway: gateway, cancel: cancel}
	if a.terminalInputUses == nil {
		a.terminalInputUses = make(map[*terminalInputUse]struct{})
	}
	a.terminalInputUses[use] = struct{}{}
	return ctx, func() {
		cancel()
		a.sessionMu.Lock()
		delete(a.terminalInputUses, use)
		a.sessionMu.Unlock()
	}, true
}

func (a *app) cancelTerminalInputsForLogin(token string) {
	// The caller holds sessionMu, just as it does for other interactive uses.
	for use := range a.terminalInputUses {
		if use.token == token {
			use.cancel()
		}
	}
}

func (a *app) revalidateTerminalInputs(ctx context.Context) {
	a.sessionMu.Lock()
	uses := make([]*terminalInputUse, 0, len(a.terminalInputUses))
	for use := range a.terminalInputUses {
		uses = append(uses, use)
	}
	a.sessionMu.Unlock()
	for _, use := range uses {
		if !a.terminalInputStillAllowed(ctx, use) {
			use.cancel()
		}
	}
}

func (a *app) terminalInputStillAllowed(ctx context.Context, use *terminalInputUse) bool {
	login, ok, err := a.loadValidatedLogin(ctx, use.token)
	if err != nil || !ok || login.UserID != use.user {
		return false
	}
	allowed, err := a.tenantGatewayAllowed(ctx, use.user, use.gateway, "terminal.input")
	return err == nil && allowed
}
