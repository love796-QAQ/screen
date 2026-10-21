package updates

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestDownloadRangeResume(t *testing.T) {
	for _, mode := range []string{"resume", "ignored", "wrong-range", "different-release", "complete-416"} {
		t.Run(mode, func(t *testing.T) {
			old := PrivateDir
			PrivateDir = t.TempDir()
			t.Cleanup(func() { PrivateDir = old })
			body := []byte(strings.Repeat("abcdefgh", 2048))
			calls := 0
			secondRange := ""
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == 1 {
					w.Header().Set("Content-Length", fmt.Sprint(len(body)))
					w.WriteHeader(200)
					w.Write(body[:1024])
					return
				}
				secondRange = r.Header.Get("Range")
				if mode == "different-release" && secondRange != "" {
					t.Error("mixed releases")
				}
				if mode == "complete-416" {
					w.WriteHeader(416)
					return
				}
				if mode == "ignored" || mode == "different-release" {
					w.Write(body)
					return
				}
				start := 1024
				if mode == "wrong-range" {
					start++
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(body)-1, len(body)))
				w.WriteHeader(206)
				w.Write(body[start:])
			}))
			defer server.Close()
			u, _ := url.Parse(server.URL + "/bundle")
			env := Envelope{ManifestJSON: "original", Signature: "sig", PackageSize: int64(len(body))}
			s := &Status{TotalBytes: int64(len(body))}
			if e := download(server.Client(), u, env, s); e == nil {
				t.Fatal("interrupted response accepted")
			}
			if mode == "different-release" {
				env.ManifestJSON = "another-release"
			}
			if mode == "complete-416" {
				os.WriteFile(PrivateDir+"/package.tmp", body, 0600)
			}
			e := download(server.Client(), u, env, s)
			if mode == "wrong-range" {
				if e == nil {
					t.Fatal("wrong range accepted")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			b, _ := os.ReadFile(PrivateDir + "/package.tmp")
			if string(b) != string(body) {
				t.Fatal("resumed package differs")
			}
			if mode != "different-release" && secondRange == "" {
				t.Fatal("missing Range request")
			}
		})
	}
}
