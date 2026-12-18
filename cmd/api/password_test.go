package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"
)

func TestRegisterEmailPhoneAndPasswordPolicy(t *testing.T) {
	_, client, other := accountServer(t)

	// 缺少邮箱
	if status, _, _ := client.request("POST", "/api/auth/register", map[string]string{
		"username": "noemail",
		"password": "Good@Pass1",
	}); status != 400 {
		t.Fatalf("expected 400 without email, got %d", status)
	}

	// 手机号格式非法
	if status, _, _ := client.request("POST", "/api/auth/register", map[string]string{
		"username": "badphone",
		"email":    "badphone@example.test",
		"phone":    "12345",
		"password": "Good@Pass1",
	}); status != 400 {
		t.Fatalf("expected 400 for invalid phone, got %d", status)
	}

	// 密码不满足 8-16 位 + 字母 + 数字 + 特殊字符
	badPasswords := []string{
		"Ab1!567",           // 7位过短
		"Ab1!5678901234567", // 17位过长
		"abcdefgh1",         // 缺特殊字符
		"abcdefgh!",         // 缺数字
		"12345678!",         // 缺字母
		"Good @Pass1",       // 含空格
	}
	for _, pwd := range badPasswords {
		if status, _, _ := client.request("POST", "/api/auth/register", map[string]string{
			"username": "pwdcheck",
			"email":    "pwdcheck@example.test",
			"password": pwd,
		}); status != 400 {
			t.Fatalf("expected 400 for weak password %q, got %d", pwd, status)
		}
	}

	// 正常注册（含可选手机号）
	status, body, _ := client.request("POST", "/api/auth/register", map[string]string{
		"username":    "alice_ok",
		"displayName": "Alice",
		"email":       "Alice@Example.Test",
		"phone":       "13800138000",
		"password":    "Good@Pass1",
	})
	if status != 201 {
		t.Fatalf("register valid account failed: %d %s", status, body)
	}
	var user User
	if err := json.Unmarshal(body, &user); err != nil {
		t.Fatal(err)
	}
	if user.Email != "alice@example.test" || user.Phone != "13800138000" {
		t.Fatalf("unexpected email/phone: %+v", user)
	}

	// 邮箱重复（忽略大小写）应返回 409
	if status, _, _ := other.request("POST", "/api/auth/register", map[string]string{
		"username": "alice_dup",
		"email":    "ALICE@example.test",
		"password": "Good@Pass1",
	}); status != 409 {
		t.Fatalf("expected 409 for duplicate email, got %d", status)
	}
}

func TestLoginRememberMeCookiePersistence(t *testing.T) {
	_, client, _ := accountServer(t)
	registerAccount(t, client, "remember_user")

	// 不勾选记住我 -> 会话级 Cookie（不含 Max-Age）
	status, _, headers := client.request("POST", "/api/auth/login", map[string]any{
		"username":   "remember_user",
		"password":   "Test-pass-2026!",
		"rememberMe": false,
	})
	if status != 200 {
		t.Fatalf("login without rememberMe failed: %d", status)
	}
	cookieHeader := headers.Get("Set-Cookie")
	if strings.Contains(cookieHeader, "Max-Age=") || strings.Contains(cookieHeader, "Expires=") {
		t.Fatalf("expected session cookie without Max-Age/Expires, got: %s", cookieHeader)
	}

	// 勾选记住我 -> 30 天持久化 Cookie
	status, _, headers = client.request("POST", "/api/auth/login", map[string]any{
		"username":   "remember_user",
		"password":   "Test-pass-2026!",
		"rememberMe": true,
	})
	if status != 200 {
		t.Fatalf("login with rememberMe failed: %d", status)
	}
	cookieHeader = headers.Get("Set-Cookie")
	if !strings.Contains(cookieHeader, "Max-Age=2592000") {
		t.Fatalf("expected 30-day persistent cookie, got: %s", cookieHeader)
	}
}

func TestPasswordResetViaEmailCode(t *testing.T) {
	s, admin, userClient := accountServer(t)
	registerAccount(t, userClient, "reset_user")

	sendWithCaptcha := func(email string) (int, []byte) {
		t.Helper()
		captchaID := userClient.captcha("password_reset", "12345", time.Now())
		status, body, _ := userClient.request("POST", "/api/auth/password/reset/send", map[string]string{
			"email":       email,
			"captchaId":   captchaID,
			"captchaCode": "12345",
		})
		return status, body
	}

	// 缺少图形验证码应返回 400
	if status, _, _ := userClient.request("POST", "/api/auth/password/reset/send", map[string]string{
		"email": "reset_user@example.test",
	}); status != 400 {
		t.Fatalf("expected 400 without captcha, got %d", status)
	}

	// 未配置 SMTP 时返回 503
	if status, _ := sendWithCaptcha("reset_user@example.test"); status != 503 {
		t.Fatalf("expected 503 when SMTP unconfigured, got %d", status)
	}

	// 配置管理员 SMTP 并接管发送钩子
	loginPlatformAdmin(t, s, admin, "mail_admin")
	if status, body, _ := admin.request("POST", "/api/admin/mail/settings", map[string]any{
		"host":     "smtp.example.test",
		"port":     465,
		"tls":      "tls",
		"username": "noreply@example.test",
		"from":     "noreply@example.test",
		"password": "smtp-secret-password",
	}); status != 200 {
		t.Fatalf("save SMTP settings failed: %d %s", status, body)
	}

	var sentRecipient, sentCode string
	sendCount := 0
	admin.mail.deliver = func(_ context.Context, _ smtpConfig, _, recipient, code string) error {
		sendCount++
		sentRecipient = recipient
		sentCode = code
		return nil
	}

	// 未注册邮箱：返回 200 模糊提示，且不实际发信
	status, body := sendWithCaptcha("nobody@example.test")
	if status != 200 || sendCount != 0 {
		t.Fatalf("expected blurred 200 without sending mail for unknown email: status=%d count=%d body=%s", status, sendCount, body)
	}

	// 已注册邮箱：返回 200 并发送 6 位验证码
	status, body = sendWithCaptcha("reset_user@example.test")
	if status != 200 || sendCount != 1 || sentRecipient != "reset_user@example.test" || len(sentCode) != 6 {
		t.Fatalf("expected reset mail sent: status=%d count=%d recipient=%s code=%s body=%s", status, sendCount, sentRecipient, sentCode, body)
	}
	var sentResp struct {
		ChallengeID string `json:"challengeId"`
	}
	if err := json.Unmarshal(body, &sentResp); err != nil || sentResp.ChallengeID == "" {
		t.Fatalf("invalid send response: %s", body)
	}

	// 错误验证码失败
	if status, _, _ := userClient.request("POST", "/api/auth/password/reset", map[string]string{
		"email":       "reset_user@example.test",
		"challengeId": sentResp.ChallengeID,
		"code":        "000000",
		"newPassword": "New@Pass2026",
	}); status != 400 {
		t.Fatalf("expected 400 for wrong reset code, got %d", status)
	}

	// 正确验证码重置成功
	if status, body, _ := userClient.request("POST", "/api/auth/password/reset", map[string]string{
		"email":       "reset_user@example.test",
		"challengeId": sentResp.ChallengeID,
		"code":        sentCode,
		"newPassword": "New@Pass2026",
	}); status != 200 {
		t.Fatalf("expected 200 for valid reset, got %d %s", status, body)
	}

	// 重置后原有会话应失效
	if status, _, _ := userClient.request("GET", "/api/auth/me", nil); status != 401 {
		t.Fatalf("expected old session invalidated after password reset, got %d", status)
	}

	// 旧密码不可再登录，新密码可登录
	if status, _, _ := userClient.request("POST", "/api/auth/login", map[string]any{
		"username": "reset_user",
		"password": "Test-pass-2026!",
	}); status != 401 {
		t.Fatalf("expected old password rejected, got %d", status)
	}
	if status, body, _ := userClient.request("POST", "/api/auth/login", map[string]any{
		"username": "reset_user",
		"password": "New@Pass2026",
	}); status != 200 {
		t.Fatalf("expected new password accepted, got %d %s", status, body)
	}
}

func TestChangePasswordAndRevokeOtherSessions(t *testing.T) {
	_, deviceA, deviceB := accountServer(t)
	registerAccount(t, deviceA, "change_user")

	// 设备 B 登录同一账号
	if status, body, _ := deviceB.request("POST", "/api/auth/login", map[string]any{
		"username": "change_user",
		"password": "Test-pass-2026!",
	}); status != 200 {
		t.Fatalf("deviceB login failed: %d %s", status, body)
	}

	// 错误的当前密码应被拒绝
	if status, _, _ := deviceA.request("POST", "/api/account/password", map[string]string{
		"currentPassword": "Wrong@Pass1",
		"newPassword":     "Next@Pass2026",
	}); status != 400 {
		t.Fatalf("expected 400 for wrong current password, got %d", status)
	}

	// 新旧密码相同应被拒绝
	if status, _, _ := deviceA.request("POST", "/api/account/password", map[string]string{
		"currentPassword": "Test-pass-2026!",
		"newPassword":     "Test-pass-2026!",
	}); status != 400 {
		t.Fatalf("expected 400 for unchanged password, got %d", status)
	}

	// 正常修改密码
	if status, body, _ := deviceA.request("POST", "/api/account/password", map[string]string{
		"currentPassword": "Test-pass-2026!",
		"newPassword":     "Next@Pass2026",
	}); status != 200 {
		t.Fatalf("change password failed: %d %s", status, body)
	}

	// 设备 A（当前会话）仍有效，设备 B（其他会话）已下线
	if status, _, _ := deviceA.request("GET", "/api/auth/me", nil); status != 200 {
		t.Fatalf("expected current session kept alive, got %d", status)
	}
	if status, _, _ := deviceB.request("GET", "/api/auth/me", nil); status != 401 {
		t.Fatalf("expected other session revoked, got %d", status)
	}

	// 新设备用新密码可登录
	jar, _ := cookiejar.New(nil)
	deviceC := accountClient{client: &http.Client{Jar: jar}, base: deviceA.base, t: t, auth: deviceA.auth, mail: deviceA.mail}
	if status, body, _ := deviceC.request("POST", "/api/auth/login", map[string]any{
		"username": "change_user",
		"password": "Next@Pass2026",
	}); status != 200 {
		t.Fatalf("login with changed password failed: %d %s", status, body)
	}
}

func TestUpdateAccountProfile(t *testing.T) {
	_, userA, userB := accountServer(t)
	registerAccount(t, userA, "profile_a")
	registerAccount(t, userB, "profile_b")

	// 无效邮箱与无效手机号被拦截
	if status, _, _ := userA.request("POST", "/api/account/profile", map[string]string{
		"email": "not-an-email",
	}); status != 400 {
		t.Fatalf("expected 400 for invalid email, got %d", status)
	}
	if status, _, _ := userA.request("POST", "/api/account/profile", map[string]string{
		"email": "new-a@example.test",
		"phone": "12345",
	}); status != 400 {
		t.Fatalf("expected 400 for invalid phone, got %d", status)
	}

	// 邮箱已被他人绑定返回 409
	if status, _, _ := userA.request("POST", "/api/account/profile", map[string]string{
		"email": "PROFILE_B@example.test",
	}); status != 409 {
		t.Fatalf("expected 409 for email owned by another user, got %d", status)
	}

	// 正常更新邮箱和手机号
	status, body, _ := userA.request("POST", "/api/account/profile", map[string]string{
		"email": "Updated-A@Example.Test",
		"phone": "13900139000",
	})
	if status != 200 {
		t.Fatalf("update profile failed: %d %s", status, body)
	}
	var updated User
	if err := json.Unmarshal(body, &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Email != "updated-a@example.test" || updated.Phone != "13900139000" {
		t.Fatalf("unexpected updated profile: %+v", updated)
	}

	// 重新查询 /api/auth/me 确认已持久化
	status, body, _ = userA.request("GET", "/api/auth/me", nil)
	if status != 200 {
		t.Fatalf("auth me failed: %d %s", status, body)
	}
	var me User
	if err := json.Unmarshal(body, &me); err != nil {
		t.Fatal(err)
	}
	if me.Email != "updated-a@example.test" || me.Phone != "13900139000" {
		t.Fatalf("expected persisted profile, got %+v", me)
	}
}
