package main

import (
	"database/sql"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func isDefaultDeliverSMTP(fn any) bool {
	return reflect.ValueOf(fn).Pointer() == reflect.ValueOf(deliverSMTP).Pointer()
}

func (a *authService) accountRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/account/password", a.changePassword)
	mux.HandleFunc("POST /api/account/profile", a.updateAccountProfile)
}

// sendPasswordResetCode 发送忘记密码邮件验证码：必须先通过图形验证码校验，
// 且对未注册/已停用邮箱返回模糊成功提示，避免泄露邮箱是否已注册。
func (a *authService) sendPasswordResetCode(w http.ResponseWriter, r *http.Request) {
	if a.resetLimited(r, "send") {
		http.Error(w, "尝试过于频繁，请稍后再试", 429)
		return
	}
	var input struct {
		captchaInput
		Email string `json:"email"`
	}
	if readLimitedJSON(w, r, &input, 4096) != nil {
		http.Error(w, "请求参数无效", 400)
		return
	}
	if !a.checkCaptcha(w, r, "password_reset", input.captchaInput) {
		return
	}
	email, valid := emailAddress(input.Email)
	if !valid {
		http.Error(w, "请填写有效的邮箱地址", 400)
		return
	}
	normalizedEmail := strings.ToLower(email)
	if a.mail == nil {
		http.Error(w, errMailNotConfigured.Error(), 503)
		return
	}
	_, enabled, err := a.mail.getConfig()
	if err != nil {
		http.Error(w, "无法读取邮件设置", 500)
		return
	}
	if !enabled {
		http.Error(w, errMailNotConfigured.Error(), 503)
		return
	}
	peer := requestPeer(r)
	emailKey := hashedRateKey("pwd-reset-email", normalizedEmail)
	if a.resetBucketLimited(emailKey+"-1m", 1, time.Minute) ||
		a.resetBucketLimited(emailKey+"-10m", 5, 10*time.Minute) ||
		a.resetBucketLimited("pwd-reset-peer:"+peer, 10, 10*time.Minute) {
		http.Error(w, "发送过于频繁，请稍后再试", 429)
		return
	}

	var userID, username, displayName string
	var disabled bool
	err = a.store.reader().QueryRowContext(r.Context(), `SELECT id, username, display_name, EXISTS (SELECT 1 FROM disabled_family_users WHERE user_id=users.id)
		FROM users WHERE lower(email)=?`, normalizedEmail).Scan(&userID, &username, &displayName, &disabled)
	if errors.Is(err, sql.ErrNoRows) || disabled {
		// 模糊响应：返回结构一致的伪造 challengeId，不暴露邮箱是否已注册，也不记录真实发送尝试。
		writeJSON(w, 200, map[string]any{
			"challengeId": randomID(),
			"expiresIn":   int(mailCodeLifetime.Seconds()),
			"message":     "如果该邮箱已注册，验证码已发送至你的邮箱，请注意查收",
		})
		return
	}
	if err != nil {
		http.Error(w, "无法处理密码重置请求", 500)
		return
	}

	code, err := randomDigits(6, 1000000)
	if err != nil {
		http.Error(w, "无法生成邮件验证码", 500)
		return
	}
	binding := "password-reset:" + normalizedEmail
	id, ok := a.mail.codes.issue(binding, code, time.Now(), mailCodeLifetime, 5)
	if !ok {
		http.Error(w, "验证码服务忙，请稍后重试", 429)
		return
	}
	if err := a.mail.sendPasswordResetForUser(r.Context(), mailActor{
		Type:        mailActorFamilyUser,
		ID:          userID,
		Username:    username,
		DisplayName: displayName,
	}, email, code); err != nil {
		a.mail.codes.remove(id)
		if errors.Is(err, errMailNotConfigured) {
			http.Error(w, err.Error(), 503)
			return
		}
		http.Error(w, "邮件发送失败，请稍后重试或联系管理员", 502)
		return
	}
	writeJSON(w, 200, map[string]any{
		"challengeId": id,
		"expiresIn":   int(mailCodeLifetime.Seconds()),
		"message":     "如果该邮箱已注册，验证码已发送至你的邮箱，请注意查收",
	})
}

// resetPassword 校验邮件验证码并重置密码，同时撤销该用户全部已有会话。
func (a *authService) resetPassword(w http.ResponseWriter, r *http.Request) {
	if a.resetLimited(r, "submit") {
		http.Error(w, "尝试过于频繁，请稍后再试", 429)
		return
	}
	var input struct {
		Email       string `json:"email"`
		ChallengeID string `json:"challengeId"`
		Code        string `json:"code"`
		NewPassword string `json:"newPassword"`
	}
	if readLimitedJSON(w, r, &input, 4096) != nil {
		http.Error(w, "重置密码信息无效", 400)
		return
	}
	email, valid := emailAddress(input.Email)
	if !valid {
		http.Error(w, "请填写有效的邮箱地址", 400)
		return
	}
	if err := validatePassword(input.NewPassword); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if a.mail == nil {
		http.Error(w, errMailNotConfigured.Error(), 503)
		return
	}
	normalizedEmail := strings.ToLower(email)
	binding := "password-reset:" + normalizedEmail
	if !a.mail.codes.verify(input.ChallengeID, binding, input.Code, time.Now()) {
		http.Error(w, "邮件验证码错误、已使用或已失效", 400)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(input.NewPassword), 12)
	if err != nil {
		http.Error(w, "无法处理密码", 500)
		return
	}

	a.store.writerMutex().Lock()
	defer a.store.writerMutex().Unlock()
	tx, err := a.store.Begin()
	if err != nil {
		http.Error(w, "重置密码失败", 500)
		return
	}
	defer tx.Rollback()
	var userID string
	var disabled bool
	err = tx.QueryRow(`SELECT id, EXISTS (SELECT 1 FROM disabled_family_users WHERE user_id=users.id)
		FROM users WHERE lower(email)=?`, normalizedEmail).Scan(&userID, &disabled)
	if err != nil || disabled {
		http.Error(w, "邮件验证码错误、已使用或已失效", 400)
		return
	}
	if _, err := tx.Exec("UPDATE users SET password_hash=? WHERE id=?", hash, userID); err != nil {
		http.Error(w, "重置密码失败", 500)
		return
	}
	if _, err := tx.Exec("DELETE FROM sessions WHERE user_id=?", userID); err != nil {
		http.Error(w, "重置密码失败", 500)
		return
	}
	if err := tx.Commit(); err != nil {
		http.Error(w, "重置密码失败", 500)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// changePassword 已登录用户在家长模式下修改当前账号密码，并撤销其他设备会话。
func (a *authService) changePassword(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		http.Error(w, "请先登录", 401)
		return
	}
	if a.otherLimited("change-password:"+u.ID, 10, 10*time.Minute) {
		http.Error(w, "尝试过于频繁，请稍后再试", 429)
		return
	}
	var input struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if readLimitedJSON(w, r, &input, 4096) != nil || len(input.CurrentPassword) == 0 || len(input.CurrentPassword) > 72 {
		http.Error(w, "请填写当前密码和新密码", 400)
		return
	}
	if err := validatePassword(input.NewPassword); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if input.CurrentPassword == input.NewPassword {
		http.Error(w, "新密码不能与当前密码相同", 400)
		return
	}
	var currentHash []byte
	if err := a.store.QueryRow("SELECT password_hash FROM users WHERE id=?", u.ID).Scan(&currentHash); err != nil {
		http.Error(w, "无法读取账号信息", 500)
		return
	}
	if bcrypt.CompareHashAndPassword(currentHash, []byte(input.CurrentPassword)) != nil {
		http.Error(w, "当前密码不正确", 400)
		return
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(input.NewPassword), 12)
	if err != nil {
		http.Error(w, "无法处理密码", 500)
		return
	}

	currentSessionHash := ""
	if c, err := r.Cookie(a.cookieName); err == nil {
		currentSessionHash = tokenHash(c.Value)
	}

	a.store.writerMutex().Lock()
	defer a.store.writerMutex().Unlock()
	tx, err := a.store.Begin()
	if err != nil {
		http.Error(w, "修改密码失败", 500)
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE users SET password_hash=? WHERE id=?", newHash, u.ID); err != nil {
		http.Error(w, "修改密码失败", 500)
		return
	}
	if currentSessionHash != "" {
		if _, err := tx.Exec("DELETE FROM sessions WHERE user_id=? AND hash!=?", u.ID, currentSessionHash); err != nil {
			http.Error(w, "修改密码失败", 500)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		http.Error(w, "修改密码失败", 500)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// updateAccountProfile 已登录用户在家长模式下绑定或修改邮箱（必填）与手机号（选填）；
// 可选 timezone 非空时一并更新家庭时区并在同事务内按新时区重建各档案复习投影（R13 第二步）。
// 未提供 timezone 时行为与原接口一致（不改时区、不触发重建）。
func (a *authService) updateAccountProfile(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		http.Error(w, "请先登录", 401)
		return
	}
	var input struct {
		Email    string `json:"email"`
		Phone    string `json:"phone"`
		Timezone string `json:"timezone,omitempty"`
	}
	if readLimitedJSON(w, r, &input, 4096) != nil {
		http.Error(w, "资料信息无效", 400)
		return
	}
	email, validEmail := emailAddress(input.Email)
	if !validEmail {
		http.Error(w, "请填写有效的邮箱地址（用于找回密码等安全通知）", 400)
		return
	}
	normalizedEmail := strings.ToLower(email)
	phone, validPhone := normalizePhone(input.Phone)
	if !validPhone {
		http.Error(w, "手机号格式不正确，请填写11位手机号或留空", 400)
		return
	}
	timezone := strings.TrimSpace(input.Timezone)
	if timezone != "" {
		if _, err := time.LoadLocation(timezone); err != nil {
			http.Error(w, "时区无效", 400)
			return
		}
	}

	a.store.writerMutex().Lock()
	defer a.store.writerMutex().Unlock()
	tx, err := a.store.Begin()
	if err != nil {
		http.Error(w, "保存联系方式失败", 500)
		return
	}
	defer tx.Rollback()
	var conflictID string
	if tx.QueryRow("SELECT id FROM users WHERE lower(email)=? AND id!=?", normalizedEmail, u.ID).Scan(&conflictID) == nil {
		http.Error(w, "该邮箱已被其他账号绑定", 409)
		return
	}
	if timezone != "" {
		if _, err := tx.Exec("UPDATE users SET email=?, phone=?, timezone=? WHERE id=?", normalizedEmail, phone, timezone, u.ID); err != nil {
			http.Error(w, "保存联系方式失败", 500)
			return
		}
		// 时区变更同事务重建投影：按新时区对该家庭每个档案全量重放 attempts_v2 合并历史。
		// 当日已生成的 daily_review_plans 版本与题目冻结不变（其 scheduler_version 不在此改写）。
		learnerRows, err := tx.Query("SELECT id FROM learners WHERE user_id=? ORDER BY created_at ASC,id ASC", u.ID)
		if err != nil {
			http.Error(w, "保存时区失败", 500)
			return
		}
		var learnerIDs []string
		for learnerRows.Next() {
			var lid string
			if err := learnerRows.Scan(&lid); err != nil {
				learnerRows.Close()
				http.Error(w, "保存时区失败", 500)
				return
			}
			learnerIDs = append(learnerIDs, lid)
		}
		if err := learnerRows.Err(); err != nil {
			learnerRows.Close()
			http.Error(w, "保存时区失败", 500)
			return
		}
		learnerRows.Close()
		for _, lid := range learnerIDs {
			attempts, err := loadLearnerAttempts(tx, u.ID, lid, nil)
			if err != nil {
				http.Error(w, "保存时区失败", 500)
				return
			}
			if err := rebuildReviewProjectionTx(r.Context(), tx, u.ID, lid, attempts); err != nil {
				http.Error(w, "保存时区失败", 500)
				return
			}
		}
	} else if _, err := tx.Exec("UPDATE users SET email=?, phone=? WHERE id=?", normalizedEmail, phone, u.ID); err != nil {
		http.Error(w, "保存联系方式失败", 500)
		return
	}
	if err := tx.Commit(); err != nil {
		http.Error(w, "保存联系方式失败", 500)
		return
	}
	updated := *u
	updated.Email = normalizedEmail
	updated.Phone = phone
	writeJSON(w, 200, updated)
}
