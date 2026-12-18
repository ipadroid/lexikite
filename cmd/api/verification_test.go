package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"strings"
	"testing"
	"time"
)

func TestClientIPHeaderOnlyFromConfiguredLoopbackProxy(t *testing.T) {
	req := httptest.NewRequest("GET", "/api/auth/captcha?purpose=login", nil)
	req.Header.Set("X-Wordy-Client-IP", "192.0.2.45")
	req.RemoteAddr = "127.0.0.1:2000"
	t.Setenv("WORDY_TRUST_PROXY", "")
	if requestPeer(req) != "127.0.0.1" {
		t.Fatal("trusted header without proxy setting")
	}
	t.Setenv("WORDY_TRUST_PROXY", "loopback")
	if requestPeer(req) != "192.0.2.45" {
		t.Fatal("missing client IP from local proxy")
	}
	req.RemoteAddr = "192.0.2.89:2000"
	if requestPeer(req) != "192.0.2.89" {
		t.Fatal("external request spoofed a client IP")
	}
	req.RemoteAddr = "[::1]:2000"
	req.Header.Set("X-Wordy-Client-IP", "192.0.2.45, 192.0.2.89")
	if requestPeer(req) != "::1" {
		t.Fatal("accepted a list instead of one IP")
	}
}

func TestGraphicCaptchaRequiredForLoginAndRegistration(t *testing.T) {
	_, client, _ := accountServer(t)
	status, raw, headers := client.request("GET", "/api/auth/captcha?purpose=register", nil)
	var issued struct{ ID, Image string }
	if status != 200 || headers.Get("Cache-Control") != "no-store" || json.Unmarshal(raw, &issued) != nil {
		t.Fatalf("issue CAPTCHA: %d %s", status, raw)
	}
	encoded, ok := strings.CutPrefix(issued.Image, "data:image/png;base64,")
	data, err := base64.StdEncoding.DecodeString(encoded)
	picture, pngErr := png.Decode(bytes.NewReader(data))
	if !ok || err != nil || pngErr != nil || picture.Bounds().Dx() != 142 {
		t.Fatal("invalid CAPTCHA PNG", err, pngErr)
	}
	if len(issued.ID) != 43 || bytes.Contains(raw, []byte(`"code"`)) {
		t.Fatal("unexpected CAPTCHA response")
	}

	const register = "/api/auth/register"
	const login = "/api/auth/login"
	form := map[string]string{"username": "captcha_check", "email": "captcha@example.test", "password": "Test-pass-2026!", "captchaId": ""}
	check := func(path, id, code string, expected int) {
		t.Helper()
		form["captchaId"], form["captchaCode"] = id, code
		status, body, _ := client.request("POST", path, form)
		if status != expected {
			t.Fatalf("%s got %d, want %d: %s", path, status, expected, body)
		}
	}
	check(register, "", "", 400)
	check(register, client.captcha(register, "12345", time.Now().Add(-captchaLifetime)), "12345", 400)
	bad := client.captcha(register, "01234", time.Now())
	check(register, bad, "99999", 400)
	check(register, bad, "01234", 400)
	right := client.captcha(register, "01234", time.Now())
	check(login, right, "01234", 400)
	check(register, right, "01234", 201)
	check(register, right, "01234", 400)
	check(login, "", "", 400)
	check(login, client.captcha(login, "12345", time.Now()), "12345", 200)
}

func TestChallengeExpiryAttemptsAndSingleSuccess(t *testing.T) {
	codes := newChallenges()
	now := time.Now()
	id, _ := codes.issue("first", "123456", now, 10*time.Minute, 5)
	for i := 0; i < 5; i++ {
		if codes.verify(id, "first", "111111", now) {
			t.Fatal("accepted incorrect code")
		}
	}
	if codes.verify(id, "first", "123456", now) {
		t.Fatal("accepted exhausted code")
	}
	id, _ = codes.issue("first", "123456", now, 10*time.Minute, 5)
	if codes.verify(id, "first", "123456", now.Add(10*time.Minute)) {
		t.Fatal("accepted expired code")
	}
	id, _ = codes.issue("first", "123456", now, 10*time.Minute, 5)
	if codes.verify(id, "other", "123456", now) || !codes.verify(id, "first", "123456", now) || codes.verify(id, "first", "123456", now) {
		t.Fatal("challenge binding or single-use failed")
	}
}

func TestAdminMailSettingsAndCode(t *testing.T) {
	db, admin, user := accountServer(t)
	const settings = "/api/admin/mail/settings"
	const send = "/api/admin/mail/code/send"
	const verify = "/api/admin/mail/code/verify"
	codes := make(chan string, 1)
	admin.mail.deliver = func(_ context.Context, cfg smtpConfig, password, recipient, code string) error {
		if cfg.Host != "smtp.example.com" || password != "fixture-smtp-secret" || recipient != "student@example.com" {
			return fmt.Errorf("unexpected delivery arguments")
		}
		codes <- code
		return nil
	}
	if status, _, _ := admin.request("GET", settings, nil); status != 401 {
		t.Fatalf("anonymous settings: %d", status)
	}
	loginPlatformAdmin(t, db, admin, "mail_platform_admin")
	registerAccount(t, user, "mail_student")

	for _, path := range []string{settings, send, verify} {
		if status, _, _ := user.request("POST", path, map[string]string{}); status != 403 {
			t.Fatalf("non-admin %s: %d", path, status)
		}
	}
	if status, _, _ := user.request("GET", settings, nil); status != 403 {
		t.Fatalf("non-admin settings: %d", status)
	}
	recipient := map[string]string{"email": "student@example.com"}
	if status, _, _ := admin.request("POST", send, recipient); status != 409 {
		t.Fatalf("send before configuration: %d", status)
	}
	cfg := map[string]any{"host": "smtp.example.com", "port": 465, "tls": "tls", "username": "sender@example.com", "from": "sender@example.com", "password": "fixture-smtp-secret"}
	check := func(method, path string, input any, want int) []byte {
		t.Helper()
		status, body, _ := admin.request(method, path, input)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, body)
		}
		return body
	}
	cfg["tls"] = "plain"
	check("POST", settings, cfg, 400)
	cfg["tls"] = "tls"
	check("POST", settings, cfg, 200)
	public := check("GET", settings, nil, 200)
	if bytes.Contains(public, []byte("fixture-smtp-secret")) || !bytes.Contains(public, []byte(`"hasPassword":true`)) {
		t.Fatal("configuration response exposed or lost the secret indicator")
	}
	var stored string
	if err := db.QueryRow("SELECT value FROM app_settings WHERE key=?", mailSetting).Scan(&stored); err != nil || strings.Contains(stored, "fixture-smtp-secret") {
		t.Fatal("plaintext password stored", err)
	}
	if key, err := os.Stat(admin.mail.keyPath); err != nil || key.Mode().Perm() != 0600 {
		t.Fatal("invalid mail key permissions", err)
	}
	cfg["password"] = ""
	check("POST", settings, cfg, 200)
	cfg["host"] = "other.example.com"
	check("POST", settings, cfg, 400)

	raw := check("POST", send, recipient, 200)
	captured := <-codes
	var result struct{ ChallengeID string }
	if len(captured) != 6 || bytes.Contains(raw, []byte(`"code"`)) || json.Unmarshal(raw, &result) != nil || result.ChallengeID == "" {
		t.Fatalf("unexpected send response: %s", raw)
	}
	check("POST", send, recipient, 429)
	verifyInput := map[string]string{"email": "different@example.com", "challengeId": result.ChallengeID, "code": captured}
	check("POST", verify, verifyInput, 400)
	verifyInput["email"] = recipient["email"]
	check("POST", verify, verifyInput, 200)
	check("POST", verify, verifyInput, 400)
}

func TestSMTPImplicitTLSAndStartTLS(t *testing.T) {
	for _, mode := range []string{"tls", "starttls"} {
		t.Run(mode, func(t *testing.T) {
			config, tlsConfig, received := smtpFixture(t, mode)
			if err := sendSMTP(context.Background(), config, "test-token", "receiver@example.com", "023456", tlsConfig); err != nil {
				t.Fatal(err)
			}
			select {
			case content := <-received:
				msg, err := mail.ReadMessage(strings.NewReader(content))
				if err != nil || msg.Header.Get("To") != "<receiver@example.com>" {
					t.Fatal("invalid mail", err)
				}
				body := new(strings.Builder)
				_, err = bufio.NewReader(base64.NewDecoder(base64.StdEncoding, msg.Body)).WriteTo(body)
				if err != nil || !strings.Contains(body.String(), "023456") {
					t.Fatal("code missing from message", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("mail not delivered")
			}
		})
	}
}

// A TLS SMTP receiver which records the accepted message and rejects plaintext auth.
func smtpFixture(t *testing.T, mode string) (smtpConfig, *tls.Config, <-chan string) {
	t.Helper()
	trust := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(trust.Close)
	roots := x509.NewCertPool()
	roots.AddCert(trust.Certificate())
	certificates := trust.TLS.Certificates
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	port := ln.Addr().(*net.TCPAddr).Port
	received := make(chan string, 8)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go fixtureConnection(conn, mode, certificates, received)
		}
	}()
	return smtpConfig{Host: "127.0.0.1", Port: port, TLS: mode, Username: "smtp-user", From: "sender@example.com"},
		&tls.Config{ServerName: "127.0.0.1", RootCAs: roots, MinVersion: tls.VersionTLS12}, received
}

func fixtureConnection(conn net.Conn, mode string, certs []tls.Certificate, received chan<- string) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(12 * time.Second))
	secure := false
	upgrade := func() bool {
		next := tls.Server(conn, &tls.Config{Certificates: certs, MinVersion: tls.VersionTLS12})
		if next.Handshake() != nil {
			return false
		}
		conn, secure = next, true
		return true
	}
	if mode == "tls" && !upgrade() {
		return
	}
	write := func(s string) { _, _ = fmt.Fprint(conn, s+"\r\n") }
	reader := bufio.NewReader(conn)
	write("220 localhost test SMTP")
	authed := false
	for {
		command, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		command = strings.TrimSpace(command)
		switch {
		case strings.HasPrefix(command, "EHLO"):
			if secure {
				mechanism := "PLAIN"
				if mode == "starttls" {
					mechanism = "LOGIN"
				}
				write("250-localhost\r\n250 AUTH " + mechanism)
			} else {
				write("250-localhost\r\n250 STARTTLS")
			}
		case command == "STARTTLS":
			write("220 Ready to start TLS")
			if !upgrade() {
				return
			}
			reader = bufio.NewReader(conn)
		case secure && strings.HasPrefix(command, "AUTH PLAIN "):
			authed = command == "AUTH PLAIN "+base64.StdEncoding.EncodeToString([]byte("\x00smtp-user\x00test-token"))
			if !authed {
				write("535 Authentication failed")
				return
			}
			write("235 Authenticated")
		case secure && command == "AUTH LOGIN":
			write("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
			username, _ := reader.ReadString('\n')
			write("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
			password, _ := reader.ReadString('\n')
			authed = strings.TrimSpace(username) == base64.StdEncoding.EncodeToString([]byte("smtp-user")) &&
				strings.TrimSpace(password) == base64.StdEncoding.EncodeToString([]byte("test-token"))
			if !authed {
				write("535 Authentication failed")
				return
			}
			write("235 Authenticated")
		case authed && (strings.HasPrefix(command, "MAIL FROM:") || strings.HasPrefix(command, "RCPT TO:")):
			write("250 Accepted")
		case authed && command == "DATA":
			write("354 Send data")
			var content strings.Builder
			for {
				line, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if line == ".\r\n" {
					break
				}
				content.WriteString(line)
			}
			select {
			case received <- content.String():
				write("250 Accepted")
			default:
				write("451 Receiver full")
			}
		case command == "QUIT":
			write("221 Bye")
			return
		default:
			write("500 Unsupported")
		}
	}
}
