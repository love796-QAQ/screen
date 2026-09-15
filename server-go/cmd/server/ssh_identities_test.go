package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func testOpenSSHPrivateKey(t *testing.T) string {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func TestRequestedSSHCredentialRules(t *testing.T) {
	type result struct {
		authType string
		secret   string
		valid    bool
		supplied bool
	}
	password := "correct horse battery staple"

	got := func(password, privateKey string) result {
		authType, secret, valid, supplied := requestedSSHCredential("root", password, privateKey)
		return result{authType, secret, valid, supplied}
	}
	if value := got(password, ""); value != (result{"password", password, true, true}) {
		t.Fatalf("password selection = %#v", value)
	}
	validKey := testOpenSSHPrivateKey(t)
	if value := got(password, validKey); value != (result{"private_key", validKey, true, true}) {
		t.Fatalf("valid private key must take priority over password: %#v", value)
	}
	// A supplied invalid key wins selection and rejects the whole request; it
	// must never silently fall back to the accompanying password.
	if value := got(password, "not a private key"); value.authType != "private_key" || value.secret != "not a private key" || value.valid || !value.supplied {
		t.Fatalf("invalid private key must block password fallback: %#v", value)
	}
	if _, _, valid, supplied := requestedSSHCredential("root", "", ""); valid || supplied {
		t.Fatal("empty credential fields must be distinguishable for edit preservation")
	}
}

func TestSSHIdentityCreateAndEditValidation(t *testing.T) {
	base := sshIdentityRequest{Name: "ops", Username: "root"}
	if validSSHIdentityRequest(base) {
		t.Fatal("creating an identity with no password or private key must fail")
	}
	base.Password = "password"
	if !validSSHIdentityRequest(base) {
		t.Fatal("password identity should validate")
	}
	base.PrivateKey = "invalid key"
	if validSSHIdentityRequest(base) {
		t.Fatal("invalid private key must not fall back to password")
	}
	base.PrivateKey = ""
	base.Password = "new-password"
	if authType, secret, valid, supplied := requestedSSHCredential(base.Username, base.Password, base.PrivateKey); !supplied || !valid || authType != "password" || secret != "new-password" {
		t.Fatalf("new password must replace an existing key when no new key is supplied: %q %q %v %v", authType, secret, valid, supplied)
	}
}

func TestSSHIdentityRequestAcceptsExplicitAuthenticationType(t *testing.T) {
	passwordBody := `{"organizationId":"11111111-1111-1111-1111-111111111111","name":"fixture","username":"root","authType":"password","password":"fixture-password"}`
	request := httptest.NewRequest("POST", "/api/v1/ssh-identities", strings.NewReader(passwordBody))
	recorder := httptest.NewRecorder()
	var decoded sshIdentityRequest
	if !decodeManagementJSON(recorder, request, &decoded) || !validSSHIdentityRequest(decoded) {
		t.Fatalf("current UI password contract was rejected: status=%d", recorder.Code)
	}
	if decoded.AuthType != "password" || decoded.Password == "" || decoded.PrivateKey != "" {
		t.Fatal("current UI password contract decoded incorrectly")
	}
	key := testOpenSSHPrivateKey(t)
	if !validSSHIdentityRequest(sshIdentityRequest{Name: "key", Username: "root", AuthType: "private_key", PrivateKey: key}) {
		t.Fatal("current UI private-key contract was rejected")
	}
	if validSSHIdentityRequest(sshIdentityRequest{Name: "mismatch", Username: "root", AuthType: "password", PrivateKey: key}) {
		t.Fatal("explicit password selection must not accept a private-key field")
	}
	if !validSSHIdentityRequest(sshIdentityRequest{Name: "legacy", Username: "root", Password: "fixture-password"}) {
		t.Fatal("legacy no-authType password payload lost compatibility")
	}
	bad := httptest.NewRequest("POST", "/api/v1/ssh-identities", strings.NewReader(`{"name":"fixture","username":"root","secret":"x"}`))
	badRecorder := httptest.NewRecorder()
	if decodeManagementJSON(badRecorder, bad, &sshIdentityRequest{}) || badRecorder.Body.String() != "invalid request body\n" {
		t.Fatalf("unknown request fields must retain decoder error: %q", badRecorder.Body.String())
	}
}

func TestAdminSSHMockFormUsesDualCredentialFields(t *testing.T) {
	page, err := os.ReadFile("../../web/admin.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(page)
	for _, id := range []string{"sshDirectPassword", "sshDirectPrivateKey", "sshIdentityPassword", "sshIdentityPrivateKey"} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Fatalf("SSH mock form is missing %s", id)
		}
	}
	for _, obsolete := range []string{"sshDirectType", "sshIdentityType", "sshIdentitySecret"} {
		if strings.Contains(html, obsolete) {
			t.Fatalf("SSH mock form still exposes obsolete authentication selector field %s", obsolete)
		}
	}
	if !strings.Contains(html, "填写新凭据将替换已保存凭据；同时填写优先使用私钥") {
		t.Fatal("SSH form is missing the credential precedence warning")
	}
	for _, check := range []struct{ savePath, next string }{{"async function saveSSHSettings(event)", "function setSSHIdentityAuthType"}, {"async function saveSSHIdentity(event)", "async function deleteSSHIdentity"}} {
		start := strings.Index(html, check.savePath)
		if start < 0 {
			t.Fatalf("SSH form is missing %s", check.savePath)
		}
		end := strings.Index(html[start:], check.next)
		if end < 0 {
			t.Fatalf("SSH form is missing boundary %s", check.next)
		}
		fragment := html[start : start+end]
		if !strings.Contains(fragment, "password") || !strings.Contains(fragment, "privateKey") {
			t.Fatalf("%s does not submit both credential fields", check.savePath)
		}
	}
	if !strings.Contains(html, "authType:$('ssh") || strings.Contains(html, "secret:$('ssh") {
		t.Fatal("SSH forms do not use explicit authType with separate password/private-key fields")
	}
	for _, fragment := range []string{`id="managementIdentityPassword" type="password"`, `id="managementIdentityPrivateKey"`, `body={organizationId:oid(),name:`} {
		if !strings.Contains(html, fragment) {
			t.Fatalf("management SSH identity form is missing %q", fragment)
		}
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
