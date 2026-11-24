package httpaddress

import "testing"

func TestStartupAddressPreservesURLAndRejectsInvalidHost(t *testing.T) {
	valid := []string{"", "https://example.test/a%2Fb?foo=%2F#screen", "http://[::1]:8080/screen"}
	for _, value := range valid {
		if got, err := Kiosk(" " + value + " "); err != nil || got != value {
			t.Errorf("Kiosk(%q) = %q, %v", value, got, err)
		}
	}
	invalid := []string{"example.test:80", "http://:80", "http://example.test:", "http://example.test:abc", "http://example.test:65536", "http://example.test/a b"}
	for _, value := range invalid {
		if _, err := Kiosk(value); err == nil {
			t.Errorf("Kiosk accepted %q", value)
		}
	}
}
