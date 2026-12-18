package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFrontendEntrypointsBypassStaleValidators(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("new-login-page"), 0600)
	os.WriteFile(filepath.Join(dir, "sw.js"), []byte("new-worker"), 0600)
	os.WriteFile(filepath.Join(dir, "update.html"), []byte("repair-page"), 0600)
	handler := frontendHandler(dir)
	for _, path := range []string{"/", "/admin", "/admin/mail", "/sw.js", "/update.html"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("If-Modified-Since", "Wed, 01 Jan 2031 00:00:00 GMT")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || w.Body.Len() == 0 {
			t.Fatalf("stale entrypoint: %s status=%d", path, w.Code)
		}
		if (path == "/admin" || path == "/admin/mail") && w.Body.String() != "new-login-page" {
			t.Fatalf("admin SPA route did not serve index.html: %s body=%q", path, w.Body.String())
		}
	}
}

// appRoutePaths 须与前端 src/app/appRoutes.ts 的 APP_ROUTE_PATHS 一致。
func TestFrontendAppRoutesFallback(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("app-index"), 0600)
	os.WriteFile(filepath.Join(dir, "sw.js"), []byte("app-worker"), 0600)
	os.WriteFile(filepath.Join(dir, "update.html"), []byte("app-repair"), 0600)
	os.WriteFile(filepath.Join(dir, "manifest.webmanifest"), []byte("app-manifest"), 0600)
	os.MkdirAll(filepath.Join(dir, "assets"), 0755)
	os.WriteFile(filepath.Join(dir, "assets", "app-abc123.js"), []byte("app-asset"), 0600)
	handler := frontendHandler(dir)

	// 应用路由（含 trailing slash 归一）回退 index.html，缓存头与 /admin 同口径 no-store。
	for _, path := range []string{
		"/today", "/tasks", "/study", "/practice", "/catalog", "/progress",
		"/cards", "/library", "/audio", "/records", "/settings", "/study/",
	} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("If-Modified-Since", "Wed, 01 Jan 2031 00:00:00 GMT")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 200 || w.Body.String() != "app-index" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("app route %s: status=%d cache=%q body=%q", path, w.Code, w.Header().Get("Cache-Control"), w.Body.String())
		}
	}

	// 非 GET/HEAD 的应用路由不回退（仍走 FileServer 的 404）。
	{
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("POST", "/study", nil))
		if w.Code != 404 {
			t.Fatalf("POST app route: status=%d body=%q", w.Code, w.Body.String())
		}
	}

	// /api/* 仍 404，不回退 HTML。
	for _, path := range []string{"/api/unknown", "/api/learners"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 404 {
			t.Fatalf("api path %s: status=%d body=%q", path, w.Code, w.Body.String())
		}
	}

	// 静态资源行为不变：存在的 assets 文件照常服务且 immutable；不存在仍 404。
	{
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/assets/app-abc123.js", nil))
		if w.Code != 200 || w.Body.String() != "app-asset" || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
			t.Fatalf("asset: status=%d cache=%q body=%q", w.Code, w.Header().Get("Cache-Control"), w.Body.String())
		}
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/assets/missing.js", nil))
		if w.Code != 404 {
			t.Fatalf("missing asset: status=%d", w.Code)
		}
	}

	// 真实存在的文件不得被应用路由回退吞掉。
	for path, body := range map[string]string{
		"/sw.js": "app-worker", "/update.html": "app-repair", "/manifest.webmanifest": "app-manifest",
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || w.Body.String() != body {
			t.Fatalf("real file %s: status=%d body=%q", path, w.Code, w.Body.String())
		}
	}

	// 未知路径不回退（白名单之外仍 404），/admin 仍回退。
	{
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/unknown-route", nil))
		if w.Code != 404 {
			t.Fatalf("unknown route: status=%d body=%q", w.Code, w.Body.String())
		}
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/admin/mail", nil))
		if w.Code != 200 || w.Body.String() != "app-index" {
			t.Fatalf("admin route: status=%d body=%q", w.Code, w.Body.String())
		}
	}
}
