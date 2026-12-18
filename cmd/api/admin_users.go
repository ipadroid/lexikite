package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

type adminFamilyUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	CreatedAt   string `json:"createdAt"`
	Disabled    bool   `json:"disabled"`
}

type adminFamilyUserPage struct {
	Users    []adminFamilyUser `json:"users"`
	Total    int               `json:"total"`
	Page     int               `json:"page"`
	PageSize int               `json:"pageSize"`
}

func (a *authService) adminUserRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/admin/users", a.listAdminFamilyUsers)
	mux.HandleFunc("PATCH /api/admin/users/{id}/status", a.updateAdminFamilyUserStatus)
}

func (a *authService) listAdminFamilyUsers(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	query := strings.TrimSpace(params.Get("q"))
	if utf8.RuneCountInString(query) > 100 {
		http.Error(w, "搜索关键词不能超过 100 个字符", http.StatusBadRequest)
		return
	}
	page, validPage := adminUsersPageParam(params.Get("page"), 1, 1<<31-1)
	pageSize, validPageSize := adminUsersPageParam(params.Get("pageSize"), 20, 100)
	if !validPage || !validPageSize {
		http.Error(w, "分页参数无效", http.StatusBadRequest)
		return
	}
	result, err := a.store.listFamilyUsers(r.Context(), query, page, pageSize)
	if err != nil {
		http.Error(w, "无法加载家庭用户", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func adminUsersPageParam(raw string, defaultValue, maxValue int) (int, bool) {
	if raw == "" {
		return defaultValue, true
	}
	n, err := strconv.Atoi(raw)
	return n, err == nil && n >= 1 && n <= maxValue
}

func (s *store) listFamilyUsers(ctx context.Context, query string, page, pageSize int) (adminFamilyUserPage, error) {
	result := adminFamilyUserPage{Users: []adminFamilyUser{}, Page: page, PageSize: pageSize}
	tx, err := s.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	const filter = ` FROM users WHERE ?='' OR instr(lower(username),lower(?))>0 OR instr(lower(display_name),lower(?))>0`
	if err := tx.QueryRowContext(ctx, "SELECT count(*)"+filter, query, query, query).Scan(&result.Total); err != nil {
		return result, err
	}
	offset := int64(page-1) * int64(pageSize)
	rows, err := tx.QueryContext(ctx, `SELECT id,username,display_name,created_at,
		EXISTS (SELECT 1 FROM disabled_family_users WHERE user_id=users.id)`+filter+
		" ORDER BY username LIMIT ? OFFSET ?", query, query, query, pageSize, offset)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var user adminFamilyUser
		if err := rows.Scan(&user.ID, &user.Username, &user.DisplayName, &user.CreatedAt, &user.Disabled); err != nil {
			return result, err
		}
		result.Users = append(result.Users, user)
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	return result, tx.Commit()
}

func (a *authService) updateAdminFamilyUserStatus(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Disabled *bool `json:"disabled"`
	}
	if err := readLimitedJSON(w, r, &input, 1024); err != nil || input.Disabled == nil {
		http.Error(w, "家庭用户状态无效", http.StatusBadRequest)
		return
	}
	disabled := *input.Disabled
	actor, _ := auditActorFromRequest(r)
	err := a.store.setFamilyUserDisabled(r.Context(), actor, r.PathValue("id"), disabled)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		http.Error(w, "家庭用户不存在", http.StatusNotFound)
	case err != nil:
		http.Error(w, "无法更新家庭用户状态", http.StatusInternalServerError)
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"disabled": disabled})
	}
}

func (s *store) setFamilyUserDisabled(ctx context.Context, actor auditActor, id string, disabled bool) error {
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var username string
	var wasDisabled bool
	if err := tx.QueryRowContext(ctx, `SELECT username,
		EXISTS (SELECT 1 FROM disabled_family_users WHERE user_id=users.id)
		FROM users WHERE id=?`, id).Scan(&username, &wasDisabled); err != nil {
		return err
	}
	var sessionsRevoked int64
	if disabled {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO disabled_family_users(user_id) VALUES(?)", id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id=?", id)
		if err != nil {
			return err
		}
		sessionsRevoked, _ = res.RowsAffected()
	} else if _, err := tx.ExecContext(ctx, "DELETE FROM disabled_family_users WHERE user_id=?", id); err != nil {
		return err
	}
	if wasDisabled != disabled && actor.Type != "" && actor.ID != "" {
		action := "enable"
		summary := "启用家庭账号 @" + username
		if disabled {
			action = "disable"
			summary = "停用家庭账号 @" + username
		}
		details := map[string]any{
			"changes": map[string]auditFieldChange{
				"disabled": {From: wasDisabled, To: disabled},
			},
		}
		if disabled {
			details["sessionsRevoked"] = sessionsRevoked
		}
		if err := insertAuditLogTx(tx, auditEntry{
			Actor:         actor,
			Area:          "platform",
			Module:        "users",
			Action:        action,
			TargetType:    "family_user",
			TargetID:      id,
			TargetLabel:   "@" + username,
			Summary:       summary,
			ChangedFields: []string{"disabled"},
			Details:       details,
		}); err != nil {
			return err
		}
	}
	return tx.Commit()
}
