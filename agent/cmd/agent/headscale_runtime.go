package main

import (
	"context"
	"sync"

	"tailscale.com/ipn"
)

// The authenticated control socket can be replaced without replacing the
// node, its listeners or its access lease. Only the lease owner renews access.
type gatewayNetwork struct {
	endpoint string
	origin   string
	node     *embeddedHeadscale
	grants   chan headscaleAccessLease
	failures chan struct{}
	stop     func()
	mu       sync.RWMutex
	send     func(any) error
}

func (n *gatewayNetwork) attach(send func(any) error) {
	n.mu.Lock()
	n.send = send
	n.mu.Unlock()
}

func (n *gatewayNetwork) notify(msg envelope) {
	n.mu.RLock()
	send := n.send
	n.mu.RUnlock()
	if send != nil {
		_ = send(msg)
	}
}

func (n *gatewayNetwork) reset() {
	n.attach(nil)
	if n.stop != nil {
		n.stop()
	}
	n.stop = nil
	n.node = nil
	n.grants = nil
	n.failures = nil
	n.origin = ""
}

func (n *gatewayNetwork) bind(dir, origin string, send func(any) error) {
	if n.origin != origin {
		n.reset()
	}
	if origin == "" {
		return
	}
	n.attach(send)
	if n.node != nil {
		return
	}
	n.origin = origin
	node := newEmbeddedHeadscale(dir, origin)
	n.node = node
	n.grants = make(chan headscaleAccessLease, 4)
	n.failures = make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		maintainHeadscaleAccess(ctx, node, n.grants, n.failures, func(id, key, addr string) {
			n.notify(envelope{Type: "HEADSCALE_LAN_READY", HeadscaleURL: origin, HeadscaleNodeKey: key, HeadscaleLANPrepareID: id, HeadscaleLANLocalIPv4: addr})
		}, func() { n.notify(envelope{Type: "HEADSCALE_LAN_FAILED", HeadscaleURL: origin}) })
	}()
	n.stop = func() { cancel(); <-done; node.close() }
}

// Status can still be Starting on the first ACK. Report readiness as soon
// as the local backend changes state. Heartbeats remain the fallback.
func watchNodeReady(ctx context.Context, e *embeddedHeadscale, origin string, send func(any) error) {
	lc, err := e.client()
	if err != nil {
		return
	}
	watch, err := lc.WatchIPNBus(ctx, ipn.NotifyInitialState)
	if err != nil {
		if ctx.Err() == nil {
			requestHeadscaleEnrollment(origin, send, e)
		}
		return
	}
	defer watch.Close()
	var last ipn.State
	for {
		msg, err := watch.Next()
		if err != nil {
			return
		}
		if msg.State == nil || *msg.State == last {
			continue
		}
		last = *msg.State
		if last == ipn.Running || last == ipn.NeedsLogin {
			requestHeadscaleEnrollment(origin, send, e)
		}
	}
}
