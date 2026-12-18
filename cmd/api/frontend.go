package main

import (
	"net/http"
	"path/filepath"
	"strings"
)

// appRoutePaths 与前端 src/app/appRoutes.ts 的 APP_ROUTE_PATHS 一致：
// 学生/家长应用路由白名单，GET 时回退 index.html 供 SPA 深链/刷新；
// 模式与考试锁的合法性由前端纯路由模型纠正，服务端不感知会话模式。
var appRoutePaths = map[string]bool{
	"/today": true, "/tasks": true, "/study": true, "/practice": true,
	"/catalog": true, "/progress": true, "/cards": true, "/library": true,
	"/audio": true, "/records": true, "/settings": true,
}

// Entry points must be fetched afresh even when an older release was cached.
// Content-hashed assets can remain immutable; user data is not touched.
func frontendHandler(directory string) http.Handler {
	files := http.FileServer(http.Dir(directory))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// API 路径绝不回退前端 HTML：未知 /api/* 返回 404（纵深防御，正常由路由层处理）。
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		// 应用路由（白名单，trailing slash 归一后命中）与 /admin 同口径回退
		// index.html 且 no-store；白名单之外的真实文件仍走 FileServer，不被吞。
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && appRoutePaths[strings.TrimRight(r.URL.Path, "/")] {
			w.Header().Set("Cache-Control", "no-store, max-age=0")
			clone := r.Clone(r.Context())
			clone.Header.Del("If-Modified-Since")
			clone.Header.Del("If-None-Match")
			http.ServeFile(w, clone, filepath.Join(directory, "index.html"))
			return
		}
		isAdminRoute := r.URL.Path == "/admin" || strings.HasPrefix(r.URL.Path, "/admin/")
		if isAdminRoute {
			w.Header().Set("Cache-Control", "no-store, max-age=0")
			clone := r.Clone(r.Context())
			clone.Header.Del("If-Modified-Since")
			clone.Header.Del("If-None-Match")
			http.ServeFile(w, clone, filepath.Join(directory, "index.html"))
			return
		}
		if r.URL.Path == "/" || r.URL.Path == "/index.html" || r.URL.Path == "/sw.js" || r.URL.Path == "/update.html" {
			w.Header().Set("Cache-Control", "no-store, max-age=0")
			clone := r.Clone(r.Context())
			clone.Header.Del("If-Modified-Since")
			clone.Header.Del("If-None-Match")
			r = clone
		} else if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(w, r)
	})
}
