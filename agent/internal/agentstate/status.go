package agentstate

import (
	"os"
	"path/filepath"
	"time"
)

// Connection checks the ACK marker against the last server change and heartbeat window.
func Connection(configPath, statusDir string, now time.Time) (string, string) {
	connectedInfo, err := os.Stat(filepath.Join(statusDir, "connected"))
	if err != nil {
		if os.IsNotExist(err) {
			return "disconnected", "unknown"
		}
		return "unknown", "unknown"
	}
	age := now.Sub(connectedInfo.ModTime())
	if age < 0 || age >= 65*time.Second {
		return "disconnected", "unknown"
	}
	if configured, statErr := os.Stat(configPath); statErr == nil {
		if connectedInfo.ModTime().Before(configured.ModTime()) {
			return "disconnected", "unknown"
		}
	} else if !os.IsNotExist(statErr) {
		return "unknown", "unknown"
	}
	if _, err := os.Stat(filepath.Join(statusDir, "bound")); err == nil {
		return "connected", "bound"
	} else if os.IsNotExist(err) {
		return "connected", "unbound"
	}
	return "connected", "unknown"
}
