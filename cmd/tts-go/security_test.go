package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestInternalWorkerRejectsBrowserAndRemoteClients(t *testing.T) {
	for _, tc := range []struct {
		remote, origin, site string
		status               int
	}{
		{"127.0.0.1:1234", "", "", 200}, {"[::1]:1234", "", "", 200},
		{"192.168.1.10:1234", "", "", 403}, {"127.0.0.1:1234", "https://evil.example", "cross-site", 403},
		{"127.0.0.1:1234", "null", "", 403}, {"127.0.0.1:1234", "", "cross-site", 403}, {"127.0.0.1:1234", "http://localhost:8080", "same-site", 403},
	} {
		ran := false
		handler := internalOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ran = true; w.WriteHeader(200) }))
		r := httptest.NewRequest("POST", "http://localhost:8861/synthesize", nil)
		r.RemoteAddr = tc.remote
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Sec-Fetch-Site", tc.site)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status || ran != (tc.status == 200) {
			t.Fatalf("%+v got %d", tc, w.Code)
		}
	}
}
