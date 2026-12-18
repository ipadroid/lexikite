package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestSecurityRoleMatrixAndPrivateOwnership(t *testing.T) {
	s, admin, reader := accountServer(t)
	ur := registerAccount(t, reader, "audit-reader")
	if ur.Role != "user" {
		t.Fatal("role injection accepted")
	}
	ua := loginPlatformAdmin(t, s, admin, "audit_platform_admin")
	for _, path := range []string{"/api/admin/public/cards", "/api/admin/public/collections"} {
		if status, _, _ := reader.request("GET", path, nil); status != 403 {
			t.Fatalf("reader %s: %d", path, status)
		}
		if status, _, _ := admin.request("GET", path, nil); status != 200 {
			t.Fatalf("admin %s: %d", path, status)
		}
	}
	if status, _, _ := reader.request("GET", "/api/auth/legacy", nil); status != 403 {
		t.Fatalf("reader /api/auth/legacy: %d", status)
	}
	for _, path := range []string{"/api/cards", "/api/collections", "/api/attempts", "/api/backup", "/api/media", "/api/import/template", "/api/admin/public/cards"} {
		response, err := http.Get(admin.base + path)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 401 {
			t.Fatalf("anonymous %s: %d", path, response.StatusCode)
		}
	}
	for _, method := range []string{"GET", "POST"} {
		if status, _, _ := reader.request(method, "/api/admin/public/collections/anything/export", map[string]any{}); status != 403 {
			t.Fatalf("admin prefix bypass: %s %d", method, status)
		}
	}
	for _, action := range []string{"preview", "commit"} {
		if status, _, _ := reader.request("POST", "/api/import/"+action, map[string]any{"target": "public", "format": "csv"}); status != 403 {
			t.Fatalf("public import allowed: %d", status)
		}
	}
	if status, _, _ := reader.request("POST", "/api/auth/import-legacy", map[string]any{}); status != 403 {
		t.Fatal("legacy authorization")
	}
	group := Collection{ID: "private-reader", Name: "Reader secret", Published: true, SourceID: "system-starter"}
	reader.request("POST", "/api/collections", group)
	c := seedCards[0]
	c.ID = "reader-secret"
	c.CollectionID = group.ID
	c.Meaning = "reader-private-only"
	reader.request("POST", "/api/cards", c)
	for _, path := range []string{"/api/cards?owner=" + ur.ID, "/api/collections?userId=" + ur.ID, "/api/backup", "/api/admin/public/cards"} {
		_, body, _ := admin.request("GET", path, nil)
		if bytes.Contains(body, []byte("reader-private-only")) || bytes.Contains(body, []byte("Reader secret")) {
			t.Fatalf("admin reads private data via %s", path)
		}
	}
	if status, _, _ := admin.request("GET", "/api/collections/"+group.ID+"/export", nil); status != 401 {
		t.Fatal("platform admin must not export personal collection")
	}
	attempt := Attempt{ID: "forged-owner", CardID: c.ID, Mode: "translate", Answer: c.Word, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	if status, _, _ := admin.request("POST", "/api/attempts", attempt); status != 401 {
		t.Fatal("platform admin must not post family attempts")
	}
	// Supplying public flags, source IDs, or an owner cannot move personal content to @public.
	_, body, _ := reader.request("GET", "/api/public/collections", nil)
	if bytes.Contains(body, []byte(group.ID)) {
		t.Fatal("private published flag exposed collection")
	}
	restore := map[string]any{"version": 1, "owner": ua.ID, "cards": []Card{c}, "collections": []Collection{group}, "attempts": []Attempt{}}
	if status, _, _ := reader.request("POST", "/api/restore", restore); status != 200 {
		t.Fatal("restore failed")
	}
	if status, _, _ := admin.request("GET", "/api/cards", nil); status != 401 {
		t.Fatal("platform admin must not read family cards")
	}
	if status, _, _ := reader.request("POST", "/api/auth/login", map[string]string{"username": "' OR 1=1 --", "password": "Test-password-2026"}); status != 401 {
		t.Fatal("SQL login injection")
	}
}

func TestSecurityHostOriginsAndHeaders(t *testing.T) {
	t.Setenv("WORDY_ALLOWED_ORIGINS", "https://school.example")
	handler := localOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	for _, tc := range []struct {
		host, origin, site string
		status             int
	}{
		{"localhost:8080", "", "", 200}, {"127.0.0.1:8082", "http://localhost:8082", "same-site", 200},
		{"localhost:8080", "http://localhost:5173", "same-site", 200}, {"school.example", "https://school.example", "same-origin", 200},
		{"rebind.example:8080", "", "", 403}, {"rebind.example:8080", "http://localhost:5173", "", 403},
		{"localhost:8080", "https://evil.example", "cross-site", 403}, {"localhost:8080", "null", "cross-site", 403}, {"localhost:8080", "", "cross-site", 403},
	} {
		r := httptest.NewRequest("POST", "http://"+tc.host+"/api/cards", nil)
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Sec-Fetch-Site", tc.site)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%+v got %d", tc, w.Code)
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("X-Frame-Options") != "DENY" {
			t.Fatal("missing response protection")
		}
	}
}

func TestSecurityRejectsTrailingJSONAndOversizedFields(t *testing.T) {
	for _, body := range []string{`{"word":"apple"} {"word":"banana"}`, `{"word":"apple"}junk`, `{"word":"apple"}` + strings.Repeat(" ", 4<<20)} {
		r := httptest.NewRequest("POST", "/api/cards", strings.NewReader(body))
		var value any
		if readJSON(httptest.NewRecorder(), r, &value) == nil {
			t.Fatal("trailing data accepted")
		}
	}
	c := seedCards[0]
	c.IPA = strings.Repeat("x", 301)
	if validateCard(&c) == nil {
		t.Fatal("unbounded IPA")
	}
	c = seedCards[0]
	c.Emoji = strings.Repeat("x", 65)
	if validateCard(&c) == nil {
		t.Fatal("unbounded emoji")
	}
}

type auditTransport func(*http.Request) (*http.Response, error)

func (f auditTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestSecurityLegacyAudioProxy(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1/", "https://upload.wikimedia.org.evil.example/a", "https://user@upload.wikimedia.org/a", "https://upload.wikimedia.org:8443/a"} {
		u, _ := url.Parse(raw)
		if trustedAudioURL(u) {
			t.Fatal("untrusted redirect allowed", raw)
		}
		req := &http.Request{URL: u}
		if newAudioHTTPClient().CheckRedirect(req, []*http.Request{{}}) == nil {
			t.Fatal("missing redirect block")
		}
	}
	called := false
	client := &http.Client{Transport: auditTransport(func(r *http.Request) (*http.Response, error) {
		called = true
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("audio"))}, nil
	})}
	for _, name := range []string{"attack.svg", "attack.html", "attack.txt"} {
		w := httptest.NewRecorder()
		audioHandler(client)(w, httptest.NewRequest("GET", "/api/audio?file="+name, nil))
		if w.Code != 400 || called {
			t.Fatal("non-audio file fetched")
		}
	}
	w := httptest.NewRecorder()
	audioHandler(client)(w, httptest.NewRequest("GET", "/api/audio?file=apple.ogg", nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "audio/ogg" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("audio proxy protection")
	}
}

func TestSecurityCSVUnicodePrefixes(t *testing.T) {
	for _, s := range []string{"\ufeff=1+1", "\v=1+1", "\u2003@SUM(1)", "\t+1"} {
		if !csvTextPrefix(s) {
			t.Fatal("spreadsheet formula prefix not escaped")
		}
	}
	// Confirm exact contents survive a shared file round trip.
	r := httptest.NewRequest("GET", "/?format=csv", nil)
	w := httptest.NewRecorder()
	records := [][]string{{"安全测试", "单词", "safe", "\ufeff=1+1", "", "", "", ""}}
	writeCardSheet(w, r, "test", records)
	rows, err := readImportFile(importInput{Format: "csv", Data: w.Body.Bytes()})
	if err != nil || rows[1].values[3] != records[0][3] {
		t.Fatal("CSV round trip changed contents", err)
	}
}

func TestSecurityAdministratorCannotReadReaderPrivateUpload(t *testing.T) {
	_, _, admin, reader := sharedAccountServer(t)
	registerAccount(t, admin, "private-admin")
	registerAccount(t, reader, "private-reader")
	r, _ := http.NewRequest("POST", reader.base+"/api/media/upload?text=private-audio&speed=normal", bytes.NewReader(wave()))
	response, err := reader.client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	var media Media
	err = json.NewDecoder(response.Body).Decode(&media)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 {
		t.Fatal("upload", err, response.StatusCode)
	}
	for _, suffix := range []string{"", "/file"} {
		if status, _, _ := admin.request("GET", "/api/media/"+media.ID+suffix, nil); status != 404 {
			t.Fatal("administrator read foreign upload", suffix, status)
		}
		if status, _, _ := reader.request("GET", "/api/media/"+media.ID+suffix, nil); status != 200 {
			t.Fatal("owner cannot read upload", suffix, status)
		}
	}
	_, body, _ := admin.request("GET", "/api/media", nil)
	if bytes.Contains(body, []byte(media.ID)) {
		t.Fatal("foreign metadata leaked")
	}
}
