package main

import (
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

var errUsernameConflictWithUser = errors.New("用户名已被普通用户占用，不会升级该家庭账号，请使用专用平台管理员用户名")

// initPlatformAdmin 幂等地初始化专用平台管理员。
// 若平台管理员已存在，不修改其密码；若同名普通用户已存在，拒绝创建且不升级该普通用户。
func initPlatformAdmin(s *store, username, displayName, password string) (bool, PlatformAdmin, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	displayName = strings.TrimSpace(displayName)
	if !usernamePattern.MatchString(username) {
		return false, PlatformAdmin{}, errors.New("用户名需为 3–32 位字母、数字、下划线或短横线")
	}
	if utf8.RuneCountInString(password) < 8 || len(password) > 72 {
		return false, PlatformAdmin{}, errors.New("密码至少 8 个字符且不超过 72 字节")
	}
	if utf8.RuneCountInString(displayName) > 60 {
		return false, PlatformAdmin{}, errors.New("显示名称不能超过 60 个字符")
	}
	if displayName == "" {
		displayName = username
	}

	s.writerMutex().Lock()
	defer s.writerMutex().Unlock()

	tx, err := s.Begin()
	if err != nil {
		return false, PlatformAdmin{}, fmt.Errorf("打开事务失败: %w", err)
	}
	defer tx.Rollback()

	var existing PlatformAdmin
	err = tx.QueryRow("SELECT id,username,display_name FROM platform_admins WHERE username=?", username).
		Scan(&existing.ID, &existing.Username, &existing.DisplayName)
	if err == nil {
		existing.Role = "platform_admin"
		return false, existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, PlatformAdmin{}, fmt.Errorf("查询平台管理员失败: %w", err)
	}

	var userID string
	err = tx.QueryRow("SELECT id FROM users WHERE username=?", username).Scan(&userID)
	if err == nil {
		return false, PlatformAdmin{}, errUsernameConflictWithUser
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, PlatformAdmin{}, fmt.Errorf("查询用户表失败: %w", err)
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return false, PlatformAdmin{}, fmt.Errorf("密码加密失败: %w", err)
	}
	admin := PlatformAdmin{
		ID:          randomID(),
		Username:    username,
		DisplayName: displayName,
		Role:        "platform_admin",
	}
	if _, err := tx.Exec(
		"INSERT INTO platform_admins(id,username,display_name,password_hash,created_at) VALUES(?,?,?,?,?)",
		admin.ID, admin.Username, admin.DisplayName, hash, time.Now().UTC().Format(time.RFC3339Nano),
	); err != nil {
		return false, PlatformAdmin{}, fmt.Errorf("写入平台管理员失败: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, PlatformAdmin{}, fmt.Errorf("提交事务失败: %w", err)
	}
	return true, admin, nil
}

// runInitAdminCLI 处理 `init-admin` 子命令，避免通过明文命令行参数传递密码。
func runInitAdminCLI(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init-admin", flag.ContinueOnError)
	fs.SetOutput(stderr)
	defaultDir := os.Getenv("WORDY_DATA_DIR")
	if defaultDir == "" {
		defaultDir = "data"
	}
	dataDir := fs.String("data-dir", defaultDir, "Wordy 数据目录（默认取 WORDY_DATA_DIR 或 data）")
	username := fs.String("username", os.Getenv("WORDY_ADMIN_USERNAME"), "专用平台管理员用户名（3-32位字母/数字/_/-）")
	displayName := fs.String("display-name", os.Getenv("WORDY_ADMIN_DISPLAY_NAME"), "平台管理员显示名称（选填）")
	passwordStdin := fs.Bool("password-stdin", false, "从标准输入读取密码（避免明文命令行参数）")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if strings.TrimSpace(*username) == "" {
		fmt.Fprintln(stderr, "错误：请通过 --username 或 WORDY_ADMIN_USERNAME 指定专用平台管理员用户名")
		return 2
	}

	var password string
	if *passwordStdin {
		raw, err := io.ReadAll(io.LimitReader(stdin, 1024))
		if err != nil {
			fmt.Fprintf(stderr, "错误：读取标准输入密码失败: %v\n", err)
			return 1
		}
		password = strings.TrimRight(string(raw), "\r\n")
	} else {
		password = os.Getenv("WORDY_ADMIN_PASSWORD")
	}
	if password == "" {
		fmt.Fprintln(stderr, "错误：请通过 --password-stdin 或环境变量 WORDY_ADMIN_PASSWORD 提供管理员密码（不支持明文命令行参数）")
		return 2
	}

	if err := os.MkdirAll(filepath.Join(*dataDir, "audio"), 0700); err != nil {
		fmt.Fprintf(stderr, "错误：无法创建数据目录: %v\n", err)
		return 1
	}
	if err := os.Chmod(*dataDir, 0700); err != nil {
		fmt.Fprintf(stderr, "错误：无法设置数据目录权限: %v\n", err)
		return 1
	}
	database, err := openStore(filepath.Join(*dataDir, "wordy.db"))
	if err != nil {
		fmt.Fprintf(stderr, "错误：无法打开数据库: %v\n", err)
		return 1
	}
	defer database.Close()

	created, admin, err := initPlatformAdmin(database, *username, *displayName, password)
	if err != nil {
		fmt.Fprintf(stderr, "错误：%v\n", err)
		return 1
	}
	if created {
		fmt.Fprintf(stdout, "已创建平台管理员：%s（%s）\n", admin.Username, admin.DisplayName)
	} else {
		fmt.Fprintf(stdout, "平台管理员已存在：%s（未修改密码）\n", admin.Username)
	}
	return 0
}
