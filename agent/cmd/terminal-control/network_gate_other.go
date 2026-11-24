//go:build !linux

package main

import (
	"errors"
	"sync"
)

var localNetworkGate sync.Mutex

const networkBootID = ""

func networkBootMillis() int64 { return 0 }

func acquireNetworkGate() (func(), error) {
	if !localNetworkGate.TryLock() {
		return nil, errors.New("network operation in progress")
	}
	return localNetworkGate.Unlock, nil
}
