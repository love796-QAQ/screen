package main

import (
	"strings"
	"testing"
)

func TestMeshDeployment(t *testing.T) {
	for name, value := range map[string]string{
		"HEADSCALE_URL": "https://control.example", "HEADSCALE_API_KEY": "test",
		"HEADSCALE_ENROLL_ENABLED": "true", "HEADSCALE_MANAGE_CLIENT_POLICY": "true",
		"HEADSCALE_ENROLL_USER_ID": "1", "HEADSCALE_CLIENT_USER_ID": "2", "HEADSCALE_BROWSER_NODE_ID": "3",
		"HEADSCALE_ENROLL_POLICY_SHA256": strings.Repeat("a", 64),
		"HEADSCALE_LAN_EXPERIMENTAL":     "", "HEADSCALE_USERSPACE_EXPERIMENTAL": "", "HEADSCALE_BROWSER_AUTO_GRANTS": "",
	} {
		t.Setenv(name, value)
	}
	if err := checkMeshDeployment(false); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"HEADSCALE_ENROLL_ENABLED": "false", "HEADSCALE_MANAGE_CLIENT_POLICY": "false", "HEADSCALE_BROWSER_AUTO_GRANTS": "false", "HEADSCALE_BROWSER_NODE_ID": "", "HEADSCALE_URL": "http://control.example"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, value)
			if checkMeshDeployment(false) == nil {
				t.Fatal("invalid migration accepted")
			}
		})
	}
}

func TestMemberSessionsCancelWhileJoining(t *testing.T) {
	a := &app{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			a.joinWebLease("id", loginSession{})()
		}
	}()
	for i := 0; i < 100; i++ {
		a.cancelMemberSessions([]string{"id"})
	}
	<-done
	a.cancelMemberSessions([]string{"id"})
	if len(a.webLeases) != 0 {
		t.Fatal("revoked web lease still present")
	}
}
