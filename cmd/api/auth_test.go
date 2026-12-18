package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type accountClient struct {
	client *http.Client
	base   string
	t      *testing.T
	auth   *authService
	mail   *mailService
}

func (c accountClient) request(method, path string, value any) (int, []byte, http.Header) {
	c.t.Helper()
	var body io.Reader
	if value != nil {
		if path == "/api/auth/login" || path == "/api/auth/register" || path == "/api/admin/auth/login" {
			switch fields := value.(type) {
			case map[string]string:
				if _, overridden := fields["captchaId"]; !overridden {
					input := make(map[string]string, len(fields)+2)
					for key, field := range fields {
						input[key] = field
					}
					input["captchaId"] = c.captcha(path, "12345", time.Now())
					input["captchaCode"] = "12345"
					value = input
				}
			case map[string]any:
				if _, overridden := fields["captchaId"]; !overridden {
					input := make(map[string]any, len(fields)+2)
					for key, field := range fields {
						input[key] = field
					}
					input["captchaId"] = c.captcha(path, "12345", time.Now())
					input["captchaCode"] = "12345"
					value = input
				}
			}
		}
		raw, _ := json.Marshal(value)
		body = bytes.NewReader(raw)
	}
	r, _ := http.NewRequest(method, c.base+path, body)
	r.Header.Set("Content-Type", "application/json")
	res, err := c.client.Do(r)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, data, res.Header
}
func (c accountClient) captcha(path, code string, issued time.Time) string {
	purpose := strings.TrimPrefix(path, "/api/auth/")
	if path == "/api/admin/auth/login" {
		purpose = "admin_login"
	}
	id, ok := c.auth.captchaPool(purpose).issue(captchaBinding(purpose, "127.0.0.1"), code, issued, captchaLifetime, 1)
	if !ok {
		c.t.Fatal("test CAPTCHA capacity reached")
	}
	return id
}

func accountServer(t *testing.T) (*store, accountClient, accountClient) {
	return accountServerWithDictionary(t, nil)
}

func accountServerWithDictionary(t *testing.T, dict *dictionary) (*store, accountClient, accountClient) {
	s, dir := testStore(t)
	a := newAuth(s)
	root := http.NewServeMux()
	private := http.NewServeMux()
	admin := http.NewServeMux()
	a.routes(root)
	a.adminUserRoutes(admin)
	a.adminAuditRoutes(admin)
	mail := newMailService(a, dir)
	mail.routes(admin)
	a.adminLibraryRoutes(admin)
	a.adminImportRoutes(admin, dict)
	a.adminCollectionExportRoutes(admin)
	a.libraryRoutes(private)
	a.accountRoutes(private)
	a.importRoutes(private, dict)
	s.practiceRoutes(private)
	a.collectionExportRoutes(private)
	s.routes(private)
	s.collectionRoutes(private)
	media := newMediaService(s, dir, "")
	media.routes(private)
	newFamilyBackupService(s, media).routes(private)
	media.previewRoutes(admin, "/api/admin/media")
	dict.routes(admin, "/api/admin")
	root.Handle("/api/admin/", a.requireAdmin(admin))
	root.Handle("/api/", a.require(private))
	server := httptest.NewServer(localOnly(root))
	t.Cleanup(server.Close)
	newClient := func() accountClient {
		jar, _ := cookiejar.New(nil)
		return accountClient{client: &http.Client{Jar: jar}, base: server.URL, t: t, auth: a, mail: mail}
	}
	return s, newClient(), newClient()
}
func registerAccount(t *testing.T, c accountClient, name string) User {
	t.Helper()
	status, body, headers := c.request("POST", "/api/auth/register", map[string]string{
		"username":    name,
		"password":    "Test-pass-2026!",
		"displayName": name,
		"email":       name + "@example.test",
		"role":        "admin",
	})
	if status != 201 {
		t.Fatalf("register: %d %s", status, body)
	}
	var u User
	json.Unmarshal(body, &u)
	if !strings.Contains(headers.Get("Set-Cookie"), "HttpOnly") || !strings.Contains(headers.Get("Set-Cookie"), "SameSite=Strict") {
		t.Fatal("weak cookie")
	}
	return u
}
func loginPlatformAdmin(t *testing.T, s *store, c accountClient, name string) PlatformAdmin {
	t.Helper()
	if _, _, err := initPlatformAdmin(s, name, name, "Admin-password-2026"); err != nil {
		t.Fatalf("initPlatformAdmin: %v", err)
	}
	status, body, headers := c.request("POST", "/api/admin/auth/login", map[string]string{"username": name, "password": "Admin-password-2026"})
	if status != 200 {
		t.Fatalf("admin login: %d %s", status, body)
	}
	var admin PlatformAdmin
	json.Unmarshal(body, &admin)
	if !strings.Contains(headers.Get("Set-Cookie"), "HttpOnly") || !strings.Contains(headers.Get("Set-Cookie"), "SameSite=Strict") {
		t.Fatal("weak admin cookie")
	}
	return admin
}
func TestAuthenticationIsolationAndLogout(t *testing.T) {
	s, a, b := accountServer(t)
	if status, _, _ := a.request("GET", "/api/cards", nil); status != 401 {
		t.Fatal("anonymous data access")
	}
	ua := registerAccount(t, a, "parent")
	ub := registerAccount(t, b, "child")
	if ua.Role != "user" || ub.Role != "user" {
		t.Fatal("public registration must always assign user role")
	}
	var hash []byte
	s.QueryRow("SELECT password_hash FROM users WHERE id=?", ua.ID).Scan(&hash)
	if bytes.Contains(hash, []byte("Test-password")) {
		t.Fatal("plaintext password")
	}
	group := Collection{ID: "same-group", Name: "自己的课本"}
	a.request("POST", "/api/collections", group)
	card := seedCards[0]
	card.ID = "same-card"
	card.CollectionID = group.ID
	if status, body, _ := a.request("POST", "/api/cards", card); status != 201 {
		t.Fatal(string(body))
	}
	if status, _, _ := b.request("POST", "/api/cards", card); status != 400 {
		t.Fatal("foreign collection accepted")
	}
	b.request("POST", "/api/collections", group)
	card.Word = "cat"
	card.Meaning = "猫"
	b.request("POST", "/api/cards", card)
	_, body, _ := a.request("GET", "/api/cards", nil)
	if bytes.Contains(body, []byte(`"word":"cat"`)) {
		t.Fatal("other account overwrote card")
	}
	attempt := Attempt{ID: "same-attempt", CardID: "same-card", Mode: "translate", Answer: "apple", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	a.request("POST", "/api/attempts", attempt)
	_, body, _ = b.request("GET", "/api/attempts", nil)
	if string(bytes.TrimSpace(body)) != "[]" {
		t.Fatal("progress leaked")
	}
	_, body, _ = b.request("GET", "/api/backup", nil)
	if bytes.Contains(body, []byte("same-attempt")) {
		t.Fatal("backup leaked")
	}
	r, _ := http.NewRequest("GET", a.base+"/api/cards", nil)
	r.Header.Set("X-Wordy-Account", ub.ID)
	res, _ := a.client.Do(r)
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatal("stale client account accepted")
	}
	if status, _, _ := a.request("POST", "/api/auth/login", map[string]string{"username": "parent", "password": "wrong"}); status != 401 {
		t.Fatal("bad password")
	}
	a.request("POST", "/api/auth/logout", map[string]any{})
	if status, _, _ := a.request("GET", "/api/cards", nil); status != 401 {
		t.Fatal("logout failed")
	}
	if status, _, _ := a.request("POST", "/api/auth/login", map[string]string{"username": "parent", "password": "Test-pass-2026!"}); status != 200 {
		t.Fatal("login failed")
	}
}
func TestPublicCopiesAndDeletionAreIndependent(t *testing.T) {
	s, admin, user := accountServer(t)
	loginPlatformAdmin(t, s, admin, "platform_admin")
	registerAccount(t, user, "reader")
	if status, _, _ := user.request("POST", "/api/admin/public/collections", Collection{ID: "bad", Name: "bad", Published: true}); status != 403 {
		t.Fatal("role escalation")
	}
	group := Collection{ID: "book", Name: "公共绘本", Published: true}
	admin.request("POST", "/api/admin/public/collections", group)
	card := seedCards[0]
	card.ID = "public-apple"
	card.CollectionID = group.ID
	admin.request("POST", "/api/admin/public/cards", card)
	request := map[string]string{"requestId": "copy-request-unique"}
	status, body, _ := user.request("POST", "/api/public/collections/book/copy", request)
	if status != 201 {
		t.Fatal(string(body))
	}
	var copied struct {
		Collection Collection `json:"collection"`
		Cards      []Card     `json:"cards"`
	}
	json.Unmarshal(body, &copied)
	if len(copied.Cards) != 1 || copied.Cards[0].ID == card.ID || copied.Collection.ID == group.ID {
		t.Fatal("not deep copied")
	}
	_, again, _ := user.request("POST", "/api/public/collections/book/copy", request)
	if !bytes.Equal(bytes.TrimSpace(body), bytes.TrimSpace(again)) {
		t.Fatal("copy retry duplicated")
	}
	privateCard := copied.Cards[0]
	privateCard.Word = "banana"
	privateCard.Meaning = "香蕉"
	user.request("POST", "/api/cards", privateCard)
	_, publicBody, _ := user.request("GET", "/api/public/collections/book", nil)
	if bytes.Contains(publicBody, []byte("banana")) {
		t.Fatal("private edit changed public")
	}
	card.Word = "pear"
	admin.request("POST", "/api/admin/public/cards", card)
	_, privateBody, _ := user.request("GET", "/api/cards", nil)
	if !bytes.Contains(privateBody, []byte("banana")) || bytes.Contains(privateBody, []byte("pear")) {
		t.Fatal("public edit overwrote copy")
	}
	privateCard.Deleted = true
	user.request("POST", "/api/cards", privateCard)
	privateCard.Deleted = false
	_, stale, _ := user.request("POST", "/api/cards", privateCard)
	var tombstone Card
	json.Unmarshal(stale, &tombstone)
	if !tombstone.Deleted {
		t.Fatal("stale edit restored deletion")
	}
	privateCard.Restore = true
	user.request("POST", "/api/cards", privateCard)
	copied.Collection.Deleted = true
	user.request("POST", "/api/collections", copied.Collection)
	_, privateBody, _ = user.request("GET", "/api/cards", nil)
	var all []Card
	json.Unmarshal(privateBody, &all)
	if all[0].CollectionID != "" {
		t.Fatal("deleted collection left invalid membership")
	}
	group.Published = false
	admin.request("POST", "/api/admin/public/collections", group)
	if status, _, _ := user.request("GET", "/api/public/collections/book", nil); status != 404 {
		t.Fatal("draft exposed")
	}
	if status, _, _ := user.request("POST", "/api/public/collections/book/copy", map[string]string{"requestId": "new-copy-request"}); status != 404 {
		t.Fatal("draft copied")
	}
}
func TestMediaAndLegacyAreScoped(t *testing.T) {
	s, a, b := accountServer(t)
	registerAccount(t, a, "admin")
	registerAccount(t, b, "reader")
	status, body, _ := a.request("POST", "/api/media/resolve", map[string]any{"text": "apple", "speed": "normal"})
	if status != 200 {
		t.Fatal(string(body))
	}
	var media Media
	json.Unmarshal(body, &media)
	if status, _, _ := b.request("GET", "/api/media/"+media.ID, nil); status != 404 {
		t.Fatal("foreign audio accessible")
	}
	_, body, _ = b.request("GET", "/api/media", nil)
	if bytes.Contains(body, []byte(media.ID)) {
		t.Fatal("foreign audio text leaked")
	}
	if status, _, _ := b.request("POST", "/api/auth/import-legacy", map[string]bool{}); status != 403 {
		t.Fatal("legacy stolen")
	}
	old := seedCards[0]
	old.ID = "legacy-only"
	s.put("cards", old.ID, old)
	if status, _, _ := a.request("GET", "/api/auth/legacy", nil); status != 403 {
		t.Fatal("legacy status should be disabled")
	}
	if status, _, _ := a.request("POST", "/api/auth/import-legacy", map[string]bool{}); status != 403 {
		t.Fatal("legacy import should be disabled")
	}
}
func TestRegistrationThrottleAndOrigin(t *testing.T) {
	_, client, _ := accountServer(t)
	for i := 0; i < 21; i++ {
		status, _, _ := client.request("POST", "/api/auth/register", map[string]string{"username": "x", "password": "short"})
		if i < 20 && status != 400 {
			t.Fatal(status)
		}
		if i == 20 && status != 429 {
			t.Fatal("missing throttle", status)
		}
	}
	request, _ := http.NewRequest("POST", client.base+"/api/auth/logout", bytes.NewBufferString("{}"))
	request.Header.Set("Origin", "https://untrusted.example")
	response, err := client.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 403 {
		t.Fatal("foreign origin accepted")
	}
}
