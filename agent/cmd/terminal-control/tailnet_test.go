package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTailnetSettings(t *testing.T) {
	srv := httptest.NewServer((&service{}).handler(false))
	defer srv.Close()
	for host, want := range map[string]int{"100.64.0.42": 200, "outside.example": 403} {
		r, _ := http.NewRequest("GET", srv.URL+"/", nil)
		r.Host = host
		resp, err := srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s: %d", host, resp.StatusCode)
		}
	}
}
