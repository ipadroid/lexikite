package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

const adminUsersPath = "/api/admin/users"

func fetchAdminFamilyUsers(t *testing.T, client accountClient, query string) adminFamilyUserPage {
	t.Helper()
	status, body, _ := client.request("GET", adminUsersPath+query, nil)
	var page adminFamilyUserPage
	if status != 200 || json.Unmarshal(body, &page) != nil {
		t.Fatalf("list users: %d %s", status, body)
	}
	return page
}

func TestAdminFamilyUserListAndPermissions(t *testing.T) {
	s, admin, family := accountServer(t)
	anonymous := accountClient{client: &http.Client{}, base: admin.base, t: t}
	changePath := adminUsersPath + "/family-first/status"
	change := map[string]bool{"disabled": true}
	for _, route := range []struct {
		method, path string
		body         any
	}{
		{"GET", adminUsersPath, nil},
		{"PATCH", changePath, change},
	} {
		if status, _, _ := anonymous.request(route.method, route.path, route.body); status != 401 {
			t.Fatalf("anonymous %s %s: got %d, want 401", route.method, route.path, status)
		}
	}

	password := "Legacy-password-2026"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	const created = "2026-10-01T12:00:00Z"
	_, err = s.Exec(`INSERT INTO users(id,username,display_name,password_hash,role,created_at) VALUES
		('family-first','abc_parent','百分号%家长',?,'admin',?),
		('family-second','def_parent','家长二',?,'user',?)`, hash, created, hash, created)
	if err != nil {
		t.Fatal(err)
	}
	for _, username := range []string{"abc_parent", "def_parent"} {
		if status, body, _ := family.request("POST", "/api/auth/login", map[string]string{
			"username": username, "password": password,
		}); status != 200 {
			t.Fatalf("family login for %s: %d %s", username, status, body)
		}
		if status, _, _ := family.request("GET", adminUsersPath, nil); status != 403 {
			t.Fatalf("family list permission: got %d, want 403", status)
		}
		if status, _, _ := family.request("PATCH", changePath, change); status != 403 {
			t.Fatalf("family mutation permission: got %d, want 403", status)
		}
	}

	platform := loginPlatformAdmin(t, s, admin, "platform_ops")
	first := fetchAdminFamilyUsers(t, admin, "?pageSize=1")
	second := fetchAdminFamilyUsers(t, admin, "?page=2&pageSize=1")
	empty := fetchAdminFamilyUsers(t, admin, "?page=3&pageSize=1")
	if first.Total != 2 || first.Page != 1 || first.PageSize != 1 || len(first.Users) != 1 ||
		first.Users[0] != (adminFamilyUser{
			ID: "family-first", Username: "abc_parent", DisplayName: "百分号%家长", CreatedAt: created,
		}) || second.Total != 2 || second.Page != 2 || len(second.Users) != 1 ||
		second.Users[0].ID != "family-second" || empty.Total != 2 || empty.Users == nil || len(empty.Users) != 0 {
		t.Fatalf("unexpected page data: first=%+v second=%+v empty=%+v", first, second, empty)
	}
	for query, want := range map[string]int{" DEF_ ": 1, "家长": 2, "%": 1, "platform_ops": 0} {
		if page := fetchAdminFamilyUsers(t, admin, "?q="+url.QueryEscape(query)); page.Total != want {
			t.Errorf("search %q: got %+v, want %d matches", query, page, want)
		}
	}
	for _, query := range []string{"page=0", "page=2147483648", "pageSize=-1", "pageSize=101", "q=" + strings.Repeat("a", 101)} {
		if status, _, _ := admin.request("GET", adminUsersPath+"?"+query, nil); status != 400 {
			t.Errorf("invalid search %s: got %d, want 400", query, status)
		}
	}
	status, body, headers := admin.request("GET", adminUsersPath, nil)
	var fields struct {
		Users []map[string]json.RawMessage
	}
	if status != 200 || headers.Get("Cache-Control") != "no-store" || json.Unmarshal(body, &fields) != nil || len(fields.Users) != 2 {
		t.Fatalf("unexpected list response: %d %s", status, body)
	}
	for _, user := range fields.Users {
		if len(user) != 5 || user["id"] == nil || user["username"] == nil || user["displayName"] == nil ||
			user["createdAt"] == nil || user["disabled"] == nil {
			t.Fatalf("unexpected account fields: %s", body)
		}
	}
	if status, _, _ := admin.request("PATCH", adminUsersPath+"/"+platform.ID+"/status", change); status != 404 {
		t.Fatalf("platform administrator was addressable as a family user: %d", status)
	}
	if status, _, _ := admin.request("PATCH", changePath, map[string]string{"role": "platform_admin"}); status != 400 {
		t.Fatalf("status update without disabled flag: %d", status)
	}
	if status, _, _ := admin.request("DELETE", changePath, nil); status != 405 {
		t.Fatalf("unexpected deletion route: %d", status)
	}
}

func TestAdminFamilyUserDisableAndRestore(t *testing.T) {
	s, admin, family := accountServer(t)
	user := registerAccount(t, family, "target_parent")
	loginPlatformAdmin(t, s, admin, "platform_ops")
	statusPath := adminUsersPath + "/" + user.ID + "/status"
	jar, _ := cookiejar.New(nil)
	secondSession := accountClient{client: &http.Client{Jar: jar}, base: family.base, t: t, auth: family.auth}
	credentials := map[string]string{"username": user.Username, "password": "Test-pass-2026!"}
	if status, body, _ := secondSession.request("POST", "/api/auth/login", credentials); status != 200 {
		t.Fatalf("second session login: %d %s", status, body)
	}
	card := seedCards[0]
	card.ID = "kept-family-card"
	if err := s.scope(user.ID).put("cards", card.ID, card); err != nil {
		t.Fatal(err)
	}

	// A failed session deletion must roll back the status change.
	if _, err := s.Exec(`CREATE TRIGGER fail_session_revocation BEFORE DELETE ON sessions
		BEGIN SELECT RAISE(ABORT, 'simulated failure'); END`); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := admin.request("PATCH", statusPath, map[string]bool{"disabled": true}); status != 500 {
		t.Fatalf("failed revocation: got %d, want 500", status)
	}
	if page := fetchAdminFamilyUsers(t, admin, ""); len(page.Users) != 1 || page.Users[0].Disabled {
		t.Fatalf("failed revocation changed account status: %+v", page)
	}
	if status, _, _ := family.request("GET", "/api/auth/me", nil); status != 200 {
		t.Fatalf("failed revocation changed session: %d", status)
	}
	if _, err := s.Exec("DROP TRIGGER fail_session_revocation"); err != nil {
		t.Fatal(err)
	}

	for _, disabled := range []bool{true, true, false, false} {
		if status, body, _ := admin.request("PATCH", statusPath, map[string]bool{"disabled": disabled}); status != 200 {
			t.Fatalf("set disabled=%v: %d %s", disabled, status, body)
		}
		if page := fetchAdminFamilyUsers(t, admin, ""); len(page.Users) != 1 || page.Users[0].Disabled != disabled {
			t.Fatalf("list after disabled=%v: %+v", disabled, page)
		}
		for _, client := range []accountClient{family, secondSession} {
			for _, path := range []string{"/api/auth/me", "/api/cards"} {
				if status, _, _ := client.request("GET", path, nil); status != 401 {
					t.Fatalf("old session accepted on %s with disabled=%v: %d", path, disabled, status)
				}
			}
		}
		if disabled {
			if status, _, headers := family.request("POST", "/api/auth/login", credentials); status != 403 || headers.Get("Set-Cookie") != "" {
				t.Fatalf("disabled login created a session or returned wrong status: %d", status)
			}
			// A login that already read the account before suspension must also fail at session creation.
			response := httptest.NewRecorder()
			request := httptest.NewRequest("POST", "/api/auth/login", nil)
			if err := family.auth.session(response, request, user, false); !errors.Is(err, errFamilyUserDisabled) ||
				response.Header().Get("Set-Cookie") != "" {
				t.Fatalf("session creation accepted stale account data: err=%v", err)
			}
			var sessionCount int
			if err := s.QueryRow("SELECT count(*) FROM sessions WHERE user_id=?", user.ID).Scan(&sessionCount); err != nil || sessionCount != 0 {
				t.Fatalf("sessions survived in the database: count=%d err=%v", sessionCount, err)
			}
		}
	}

	if status, body, _ := family.request("POST", "/api/auth/login", credentials); status != 200 {
		t.Fatalf("login after restore: %d %s", status, body)
	}
	if status, body, _ := family.request("GET", "/api/cards", nil); status != 200 || !bytes.Contains(body, []byte(card.ID)) {
		t.Fatalf("family data missing after restore: %d %s", status, body)
	}
	if status, _, _ := secondSession.request("GET", "/api/auth/me", nil); status != 401 {
		t.Fatalf("new login revived another old session: %d", status)
	}
}
