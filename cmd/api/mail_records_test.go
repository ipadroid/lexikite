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
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func configureTestSMTP(t *testing.T, admin accountClient) {
	t.Helper()
	status, body, _ := admin.request("POST", "/api/admin/mail/settings", map[string]any{
		"host":     "smtp.example.test",
		"port":     465,
		"tls":      "tls",
		"username": "noreply@example.test",
		"from":     "noreply@example.test",
		"password": "fixture-smtp-secret-9988",
	})
	if status != 200 {
		t.Fatalf("save SMTP settings failed: %d %s", status, body)
	}
}

func fetchMailRecords(t *testing.T, client accountClient, query string) mailSendRecordPage {
	t.Helper()
	path := "/api/admin/mail/records"
	if query != "" {
		path += "?" + query
	}
	status, body, _ := client.request("GET", path, nil)
	if status != 200 {
		t.Fatalf("GET %s failed: %d %s", path, status, body)
	}
	var page mailSendRecordPage
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatalf("unmarshal records page: %v (%s)", err, body)
	}
	return page
}

func TestMailSendRecordsAuthorizationAndReadOnly(t *testing.T) {
	db, admin, user := accountServer(t)

	// 匿名用户返回 401
	if status, _, _ := admin.request("GET", "/api/admin/mail/records", nil); status != 401 {
		t.Fatalf("expected 401 for anonymous list, got %d", status)
	}
	if status, _, _ := admin.request("GET", "/api/admin/mail/records/nonexistent", nil); status != 401 {
		t.Fatalf("expected 401 for anonymous detail, got %d", status)
	}

	// 普通家庭用户返回 403
	registerAccount(t, user, "mail_rec_family")
	if status, _, _ := user.request("GET", "/api/admin/mail/records", nil); status != 403 {
		t.Fatalf("expected 403 for family user list, got %d", status)
	}
	if status, _, _ := user.request("GET", "/api/admin/mail/records/nonexistent", nil); status != 403 {
		t.Fatalf("expected 403 for family user detail, got %d", status)
	}

	// 平台管理员可读但不可写
	loginPlatformAdmin(t, db, admin, "mail_rec_admin")
	page := fetchMailRecords(t, admin, "")
	if page.Total != 0 || len(page.Records) != 0 {
		t.Fatalf("expected empty records, got %+v", page)
	}
	if status, _, _ := admin.request("GET", "/api/admin/mail/records/does-not-exist", nil); status != 404 {
		t.Fatalf("expected 404 for unknown record id, got %d", status)
	}
	if status, _, _ := admin.request("POST", "/api/admin/mail/records", map[string]any{}); status != 405 {
		t.Fatalf("expected 405 for POST records, got %d", status)
	}
	if status, _, _ := admin.request("DELETE", "/api/admin/mail/records/some-id", nil); status != 405 {
		t.Fatalf("expected 405 for DELETE record, got %d", status)
	}
}

func TestMailSendRecordsBothFlowsExclusionsAndRedaction(t *testing.T) {
	db, admin, userClient := accountServer(t)
	loginPlatformAdmin(t, db, admin, "mail_flow_admin")
	registerAccount(t, userClient, "alice_reset")

	// 注册一个后续会被停用的账号
	disabledClient := newAccountClient(t, userClient.base, admin.auth, admin.mail)
	registerAccount(t, disabledClient, "bob_disabled")
	var disabledID string
	if err := db.QueryRow("SELECT id FROM users WHERE username='bob_disabled'").Scan(&disabledID); err != nil {
		t.Fatal(err)
	}
	if status, body, _ := admin.request("PATCH", adminUsersPath+"/"+disabledID+"/status", map[string]bool{"disabled": true}); status != 200 {
		t.Fatalf("disable family account: %d %s", status, body)
	}

	// 未配置 SMTP 时，测试发送与密码重置均不产生发送记录
	if status, _, _ := admin.request("POST", "/api/admin/mail/code/send", map[string]string{"email": "admin-test@example.test"}); status != 409 {
		t.Fatalf("expected 409 before SMTP config, got %d", status)
	}
	captchaID := userClient.captcha("password_reset", "12345", time.Now())
	if status, _, _ := userClient.request("POST", "/api/auth/password/reset/send", map[string]string{
		"email": "alice_reset@example.test", "captchaId": captchaID, "captchaCode": "12345",
	}); status != 503 {
		t.Fatalf("expected 503 before SMTP config, got %d", status)
	}
	if page := fetchMailRecords(t, admin, ""); page.Total != 0 {
		t.Fatalf("expected 0 records before SMTP config, got %d", page.Total)
	}

	configureTestSMTP(t, admin)

	// 参数校验失败不产生记录
	if status, _, _ := admin.request("POST", "/api/admin/mail/code/send", map[string]string{"email": "not-an-email"}); status != 400 {
		t.Fatalf("expected 400 for invalid email, got %d", status)
	}
	if status, _, _ := userClient.request("POST", "/api/auth/password/reset/send", map[string]string{"email": "alice_reset@example.test"}); status != 400 {
		t.Fatalf("expected 400 for missing captcha, got %d", status)
	}

	var capturedCodes []string
	var sendingPersistedBeforeSideEffect bool
	var deliverCalls int32
	admin.mail.deliver = func(_ context.Context, _ smtpConfig, _ string, recipient, code string) error {
		atomic.AddInt32(&deliverCalls, 1)
		capturedCodes = append(capturedCodes, code)
		// 验证：在外部 SMTP 副作用执行前，记录已以 sending 状态落盘
		var sendingCount int
		if err := db.QueryRow("SELECT count(*) FROM mail_send_records WHERE status=? AND recipient_hash=?", mailStatusSending, recipientEmailHash(recipient)).Scan(&sendingCount); err == nil && sendingCount == 1 {
			sendingPersistedBeforeSideEffect = true
		}
		return nil
	}

	// 1) 未注册邮箱与已停用账号触发密码重置：返回 200 模糊响应，绝不发信、绝不记录
	for _, excludedEmail := range []string{"unknown_user@example.test", "bob_disabled@example.test"} {
		cid := userClient.captcha("password_reset", "12345", time.Now())
		status, body, _ := userClient.request("POST", "/api/auth/password/reset/send", map[string]string{
			"email": excludedEmail, "captchaId": cid, "captchaCode": "12345",
		})
		if status != 200 || !strings.Contains(string(body), "challengeId") {
			t.Fatalf("expected privacy-preserving 200 for %s: %d %s", excludedEmail, status, body)
		}
	}
	if atomic.LoadInt32(&deliverCalls) != 0 {
		t.Fatalf("expected 0 SMTP calls for unknown/disabled accounts, got %d", deliverCalls)
	}
	if page := fetchMailRecords(t, admin, ""); page.Total != 0 {
		t.Fatalf("expected 0 records for unknown/disabled accounts, got %d", page.Total)
	}

	// 2) 真实管理员测试验证码发送
	status, sendBody, headers := admin.request("POST", "/api/admin/mail/code/send", map[string]string{
		"email": "PrivateTarget@Example.Test",
	})
	if status != 200 {
		t.Fatalf("admin test send failed: %d %s", status, sendBody)
	}
	if !sendingPersistedBeforeSideEffect {
		t.Fatal("expected mail_send_records row in 'sending' state before external delivery")
	}
	testRecordID := headers.Get(mailRecordHeaderID)
	if testRecordID == "" {
		t.Fatal("expected X-Wordy-Mail-Record-Id header on test send response")
	}
	var sendResp struct {
		ChallengeID string `json:"challengeId"`
		ExpiresIn   int    `json:"expiresIn"`
	}
	if err := json.Unmarshal(sendBody, &sendResp); err != nil || sendResp.ChallengeID == "" || sendResp.ExpiresIn != 600 {
		t.Fatalf("unexpected test send response contract: %s", sendBody)
	}
	// 紧接着限流拦截（429）：不应新增记录
	if status, _, _ := admin.request("POST", "/api/admin/mail/code/send", map[string]string{"email": "PrivateTarget@Example.Test"}); status != 429 {
		t.Fatalf("expected 429 on immediate resend, got %d", status)
	}
	// 原验证码验证功能照常工作
	if status, body, _ := admin.request("POST", "/api/admin/mail/code/verify", map[string]string{
		"email": "PrivateTarget@Example.Test", "challengeId": sendResp.ChallengeID, "code": capturedCodes[0],
	}); status != 200 {
		t.Fatalf("verify test code failed: %d %s", status, body)
	}

	// 3) 真实忘记密码重置邮件发送
	cid := userClient.captcha("password_reset", "12345", time.Now())
	status, resetBody, _ := userClient.request("POST", "/api/auth/password/reset/send", map[string]string{
		"email": "alice_reset@example.test", "captchaId": cid, "captchaCode": "12345",
	})
	if status != 200 || !strings.Contains(string(resetBody), "如果该邮箱已注册") {
		t.Fatalf("password reset send failed: %d %s", status, resetBody)
	}
	// 紧接着限流拦截（429）：不应新增记录
	cid2 := userClient.captcha("password_reset", "12345", time.Now())
	if status, _, _ := userClient.request("POST", "/api/auth/password/reset/send", map[string]string{
		"email": "alice_reset@example.test", "captchaId": cid2, "captchaCode": "12345",
	}); status != 429 {
		t.Fatalf("expected 429 on rate-limited reset send, got %d", status)
	}

	// 验证列表恰好有 2 条记录，按最新优先排序
	status, listRaw, _ := admin.request("GET", "/api/admin/mail/records", nil)
	if status != 200 {
		t.Fatalf("list records failed: %d %s", status, listRaw)
	}
	var page mailSendRecordPage
	if err := json.Unmarshal(listRaw, &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Records) != 2 {
		t.Fatalf("expected 2 records, got total=%d len=%d", page.Total, len(page.Records))
	}
	if page.Records[0].MailType != mailTypePasswordReset || page.Records[1].MailType != mailTypeAdminTest {
		t.Fatalf("expected newest-first order [password_reset, admin_test], got [%s, %s]", page.Records[0].MailType, page.Records[1].MailType)
	}
	if page.Records[0].ActorType != mailActorFamilyUser || page.Records[0].ActorUsername != "alice_reset" {
		t.Fatalf("unexpected password reset actor: %+v", page.Records[0])
	}
	if page.Records[1].ID != testRecordID || page.Records[1].ActorType != mailActorPlatformAdmin || page.Records[1].ActorUsername != "mail_flow_admin" {
		t.Fatalf("unexpected admin test record: %+v", page.Records[1])
	}
	if page.Records[1].RecipientMasked != "P***t@example.test" {
		t.Fatalf("unexpected masked recipient: %s", page.Records[1].RecipientMasked)
	}

	// 详情接口与脱敏检查：绝不泄露验证码、正文、SMTP 凭证、完整私密邮箱
	status, detailRaw, _ := admin.request("GET", "/api/admin/mail/records/"+testRecordID, nil)
	if status != 200 {
		t.Fatalf("get record detail failed: %d %s", status, detailRaw)
	}
	combined := strings.ToLower(string(listRaw) + "\n" + string(detailRaw))
	for _, forbidden := range []string{
		"privatetarget@example.test",
		"alice_reset@example.test",
		"fixture-smtp-secret-9988",
		strings.ToLower(capturedCodes[0]),
		strings.ToLower(capturedCodes[1]),
		"测试验证码为",
		"密码重置验证码为",
	} {
		if strings.Contains(combined, forbidden) {
			t.Fatalf("sensitive value %q leaked in records API output", forbidden)
		}
	}
	// 数据库表本身也不存明文完整收件邮箱
	var rawLeakCount int
	if err := db.QueryRow("SELECT count(*) FROM mail_send_records WHERE lower(recipient_masked) LIKE '%privatetarget%' OR lower(recipient_masked) LIKE '%alice_reset%'").Scan(&rawLeakCount); err != nil || rawLeakCount != 0 {
		t.Fatalf("plaintext recipient stored in recipient_masked: count=%d err=%v", rawLeakCount, err)
	}
}

func TestMailSendRecordsOutcomesSMTPNoRetryAndRecovery(t *testing.T) {
	db, admin, _ := accountServer(t)
	loginPlatformAdmin(t, db, admin, "mail_outcome_admin")
	configureTestSMTP(t, admin)

	// 1) 真实 SMTP DATA 结束返回 550 拒绝码 -> failed，且不泄露原始服务商错误文本，不自动重试
	t.Run("smtp_explicit_reject_failed_no_retry", func(t *testing.T) {
		cfg, tlsCfg, connCount := customSMTPFixture(t, "reject_data")
		admin.mail.deliver = func(ctx context.Context, _ smtpConfig, _ string, recipient, code string) error {
			return sendSMTP(ctx, cfg, "test-token", recipient, code, tlsCfg)
		}
		status, _, headers := admin.request("POST", "/api/admin/mail/code/send", map[string]string{
			"email": "reject-case@example.test",
		})
		if status != 502 {
			t.Fatalf("expected 502 on SMTP reject, got %d", status)
		}
		if atomic.LoadInt32(connCount) != 1 {
			t.Fatalf("expected exactly 1 SMTP attempt (no retry), got %d", atomic.LoadInt32(connCount))
		}
		recID := headers.Get(mailRecordHeaderID)
		if recID == "" {
			t.Fatal("expected record id header even on failed send")
		}
		status, detailRaw, _ := admin.request("GET", "/api/admin/mail/records/"+recID, nil)
		if status != 200 {
			t.Fatalf("get detail failed: %d %s", status, detailRaw)
		}
		var rec mailSendRecord
		if err := json.Unmarshal(detailRaw, &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Status != mailStatusFailed || rec.FailureStage != mailStageDataCommit || rec.FailureReason != mailReasonMessageRejected {
			t.Fatalf("expected failed/data_commit/smtp_message_rejected, got %+v", rec)
		}
		if bytes.Contains(detailRaw, []byte("RAW_PROVIDER_REJECT_DETAIL")) {
			t.Fatalf("raw SMTP provider response leaked: %s", detailRaw)
		}
	})

	// 2) 真实 SMTP 收到 DATA 载荷后直接断连丢失 ACK -> uncertain，不自动重试
	t.Run("smtp_lost_ack_uncertain_no_retry", func(t *testing.T) {
		cfg, tlsCfg, connCount := customSMTPFixture(t, "drop_after_data")
		admin.mail.deliver = func(ctx context.Context, _ smtpConfig, _ string, recipient, code string) error {
			return sendSMTP(ctx, cfg, "test-token", recipient, code, tlsCfg)
		}
		status, _, headers := admin.request("POST", "/api/admin/mail/code/send", map[string]string{
			"email": "uncertain-case@example.test",
		})
		if status != 502 {
			t.Fatalf("expected 502 on lost ACK, got %d", status)
		}
		if atomic.LoadInt32(connCount) != 1 {
			t.Fatalf("expected exactly 1 SMTP attempt (no retry), got %d", atomic.LoadInt32(connCount))
		}
		recID := headers.Get(mailRecordHeaderID)
		rec, err := db.getMailSendRecord(context.Background(), recID)
		if err != nil {
			t.Fatal(err)
		}
		if rec.Status != mailStatusUncertain || rec.FailureStage != mailStageDataCommit || rec.FailureReason != mailReasonAckUncertain {
			t.Fatalf("expected uncertain/data_commit/smtp_ack_uncertain, got %+v", rec)
		}
	})

	// 3) 请求上下文中断 -> 使用独立后台上下文落盘 uncertain
	t.Run("interrupted_request_persists_uncertain", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		admin.mail.deliver = func(callCtx context.Context, _ smtpConfig, _, _, _ string) error {
			cancel()
			return callCtx.Err()
		}
		err := admin.mail.sendPasswordResetForUser(ctx, mailActor{
			Type: mailActorFamilyUser, ID: "u-cancel", Username: "cancel_user", DisplayName: "Cancel User",
		}, "cancel-user@example.test", "654321")
		if err == nil {
			t.Fatal("expected error on canceled context")
		}
		page := fetchMailRecords(t, admin, "q="+url.QueryEscape("cancel-user@example.test"))
		if page.Total != 1 || page.Records[0].Status != mailStatusUncertain || page.Records[0].FailureReason != mailReasonRequestInterrupt {
			t.Fatalf("expected uncertain/request_interrupted, got %+v", page.Records)
		}
	})

	// 4) 进程异常停止后重启 -> 遗留 sending 记录自动收敛为 uncertain/process_interrupted
	t.Run("process_restart_reconciles_sending_to_uncertain", func(t *testing.T) {
		stuck, err := db.createMailSendRecord(context.Background(), mailTypeAdminTest, "stuck@example.test", mailActor{
			Type: mailActorPlatformAdmin, ID: "adm-1", Username: "mail_outcome_admin", DisplayName: "Admin",
		}, smtpConfig{Host: "smtp.example.test", Port: 465, TLS: "tls", From: "noreply@example.test"}, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		// 模拟服务重启，初始化新的 mailService
		_ = newMailService(admin.auth, t.TempDir())
		recovered, err := db.getMailSendRecord(context.Background(), stuck.ID)
		if err != nil {
			t.Fatal(err)
		}
		if recovered.Status != mailStatusUncertain || recovered.FailureStage != mailStageProcessInterrupted || recovered.FailureReason != mailReasonProcessInterrupt {
			t.Fatalf("expected process_interrupted uncertain after restart, got %+v", recovered)
		}
	})
}

func TestMailSendRecordsFiltersSearchAndPagination(t *testing.T) {
	db, admin, _ := accountServer(t)
	loginPlatformAdmin(t, db, admin, "mail_filter_admin")

	now := time.Now().UTC()
	seed := func(offset time.Duration, mailType, status, email string, actor mailActor, stage, reason string) mailSendRecord {
		t.Helper()
		started := now.Add(offset)
		rec, err := db.createMailSendRecord(context.Background(), mailType, email, actor, smtpConfig{
			Host: "smtp.example.test", Port: 465, TLS: "tls", From: "noreply@example.test",
		}, started)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.completeMailSendRecord(rec.ID, status, stage, reason, started, started.Add(150*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		return rec
	}

	adminActor := mailActor{Type: mailActorPlatformAdmin, ID: "adm1", Username: "ops_admin", DisplayName: "运维管理员"}
	familyActor := mailActor{Type: mailActorFamilyUser, ID: "fam1", Username: "parent_li", DisplayName: "李家长"}

	// 10 天前（超出默认最近 7 天）
	oldRec := seed(-10*24*time.Hour, mailTypeAdminTest, mailStatusAccepted, "old@example.test", adminActor, "", "")
	// 最近 7 天内 4 条，按时间递增创建
	r1 := seed(-4*time.Hour, mailTypeAdminTest, mailStatusAccepted, "alpha@example.test", adminActor, "", "")
	r2 := seed(-3*time.Hour, mailTypePasswordReset, mailStatusFailed, "beta@example.test", familyActor, mailStageAuth, mailReasonAuthFailed)
	r3 := seed(-2*time.Hour, mailTypePasswordReset, mailStatusUncertain, "gamma@example.test", familyActor, mailStageDataCommit, mailReasonAckUncertain)
	r4 := seed(-1*time.Hour, mailTypeAdminTest, mailStatusAccepted, "delta@example.test", adminActor, "", "")

	// 默认最近 7 天：不包含 10 天前记录，按最新优先排序
	defaultPage := fetchMailRecords(t, admin, "")
	if defaultPage.Total != 4 {
		t.Fatalf("expected 4 records in default 7-day window, got %d", defaultPage.Total)
	}
	if defaultPage.Records[0].ID != r4.ID || defaultPage.Records[1].ID != r3.ID || defaultPage.Records[2].ID != r2.ID || defaultPage.Records[3].ID != r1.ID {
		t.Fatalf("unexpected newest-first ordering: %+v", defaultPage.Records)
	}

	// 显式日期范围可查到 10 天前记录
	widePage := fetchMailRecords(t, admin, "from="+url.QueryEscape(now.Add(-15*24*time.Hour).Format(time.RFC3339))+"&to="+url.QueryEscape(now.Add(time.Minute).Format(time.RFC3339)))
	if widePage.Total != 5 || widePage.Records[4].ID != oldRec.ID {
		t.Fatalf("expected 5 records in 15-day window including old record, got total=%d", widePage.Total)
	}

	// 按类型与状态过滤
	resetFailed := fetchMailRecords(t, admin, "type=password_reset&status=failed")
	if resetFailed.Total != 1 || resetFailed.Records[0].ID != r2.ID {
		t.Fatalf("expected r2 for password_reset+failed, got %+v", resetFailed.Records)
	}
	uncertainOnly := fetchMailRecords(t, admin, "status=uncertain")
	if uncertainOnly.Total != 1 || uncertainOnly.Records[0].ID != r3.ID {
		t.Fatalf("expected r3 for status=uncertain, got %+v", uncertainOnly.Records)
	}

	// 完整邮箱精确搜索（忽略大小写）
	byExactEmail := fetchMailRecords(t, admin, "q="+url.QueryEscape("BETA@EXAMPLE.TEST"))
	if byExactEmail.Total != 1 || byExactEmail.Records[0].ID != r2.ID {
		t.Fatalf("expected exact email match r2, got %+v", byExactEmail.Records)
	}
	// 非完整邮箱片段不能命中收件人邮箱
	byPartialEmail := fetchMailRecords(t, admin, "q="+url.QueryEscape("beta@"))
	if byPartialEmail.Total != 0 {
		t.Fatalf("expected 0 records for partial email search, got %d", byPartialEmail.Total)
	}

	// 按账号用户名/显示名搜索
	byAccount := fetchMailRecords(t, admin, "q="+url.QueryEscape("李家长"))
	if byAccount.Total != 2 || byAccount.Records[0].ID != r3.ID || byAccount.Records[1].ID != r2.ID {
		t.Fatalf("expected 2 records for account display name search, got %+v", byAccount.Records)
	}

	// 按参考编号搜索
	byRef := fetchMailRecords(t, admin, "q="+url.QueryEscape(r1.ReferenceID))
	if byRef.Total != 1 || byRef.Records[0].ID != r1.ID {
		t.Fatalf("expected r1 for referenceId search, got %+v", byRef.Records)
	}

	// 服务端分页
	page1 := fetchMailRecords(t, admin, "page=1&pageSize=2")
	page2 := fetchMailRecords(t, admin, "page=2&pageSize=2")
	if page1.Total != 4 || len(page1.Records) != 2 || page1.Records[0].ID != r4.ID || page1.Records[1].ID != r3.ID {
		t.Fatalf("unexpected page 1: %+v", page1)
	}
	if page2.Total != 4 || len(page2.Records) != 2 || page2.Records[0].ID != r2.ID || page2.Records[1].ID != r1.ID {
		t.Fatalf("unexpected page 2: %+v", page2)
	}

	// 非法参数返回 400
	for _, badQuery := range []string{
		"type=unknown",
		"status=sending",
		"from=bad-date",
		"from=2026-12-10&to=2026-12-01",
		"page=0",
		"pageSize=101",
	} {
		if status, _, _ := admin.request("GET", "/api/admin/mail/records?"+badQuery, nil); status != 400 {
			t.Fatalf("expected 400 for query %q, got %d", badQuery, status)
		}
	}
}

func newAccountClient(t *testing.T, base string, auth *authService, mail *mailService) accountClient {
	t.Helper()
	return accountClient{
		t:      t,
		base:   base,
		client: &http.Client{Timeout: 5 * time.Second},
		auth:   auth,
		mail:   mail,
	}
}

// customSMTPFixture 启动本地 TLS SMTP 服务，模拟明确拒绝或 DATA 后断连丢失 ACK。
func customSMTPFixture(t *testing.T, behavior string) (smtpConfig, *tls.Config, *int32) {
	t.Helper()
	trust := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(trust.Close)
	roots := x509.NewCertPool()
	roots.AddCert(trust.Certificate())
	certs := trust.TLS.Certificates
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var connections int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			atomic.AddInt32(&connections, 1)
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				tlsConn := tls.Server(c, &tls.Config{Certificates: certs, MinVersion: tls.VersionTLS12})
				if tlsConn.Handshake() != nil {
					return
				}
				write := func(s string) { _, _ = fmt.Fprint(tlsConn, s+"\r\n") }
				reader := bufio.NewReader(tlsConn)
				write("220 localhost test SMTP")
				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					cmd := strings.TrimSpace(line)
					switch {
					case strings.HasPrefix(cmd, "EHLO"):
						write("250-localhost\r\n250 AUTH PLAIN")
					case strings.HasPrefix(cmd, "AUTH PLAIN "):
						expected := "AUTH PLAIN " + base64.StdEncoding.EncodeToString([]byte("\x00smtp-user\x00test-token"))
						if cmd != expected {
							write("535 Authentication failed")
							return
						}
						write("235 Authenticated")
					case strings.HasPrefix(cmd, "MAIL FROM:"), strings.HasPrefix(cmd, "RCPT TO:"):
						write("250 Accepted")
					case cmd == "DATA":
						write("354 Send data")
						for {
							dataLine, err := reader.ReadString('\n')
							if err != nil {
								return
							}
							if dataLine == ".\r\n" {
								break
							}
						}
						if behavior == "reject_data" {
							write("550 5.7.1 RAW_PROVIDER_REJECT_DETAIL policy rejected")
							return
						}
						if behavior == "drop_after_data" {
							// 收到完整载荷后不返回 250 ACK 直接关闭连接，模拟丢失 ACK
							_ = tlsConn.Close()
							return
						}
						write("250 Accepted")
					case cmd == "QUIT":
						write("221 Bye")
						return
					default:
						write("500 Unsupported")
					}
				}
			}(conn)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	return smtpConfig{
			Host:     "127.0.0.1",
			Port:     port,
			TLS:      "tls",
			Username: "smtp-user",
			From:     "sender@example.com",
		},
		&tls.Config{ServerName: "127.0.0.1", RootCAs: roots, MinVersion: tls.VersionTLS12},
		&connections
}
