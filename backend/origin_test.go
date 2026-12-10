package main

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestAllowWriteOriginBehindGateway(t *testing.T) {
	tests := []struct {
		name, host, origin, site string
		dev, allowed             bool
	}{
		{"normal same origin", "nas.example:5666", "https://nas.example:5666", "same-origin", false, true},
		{"fnOS rewritten host", "unix-gateway", "https://nas.example:5666", "same-origin", false, true},
		{"fnOS proxy via domain", "127.0.0.1", "https://my-nas.example", "same-origin", false, true},
		{"cross site block", "unix-gateway", "https://evil.example", "cross-site", false, false},
		{"same site but cross origin block", "unix-gateway", "https://other.example", "same-site", false, false},
		{"unknown metadata conservative", "unix-gateway", "https://nas.example:5666", "", false, false},
		{"local dev same host", "localhost:18088", "http://localhost:18088", "same-origin", true, true},
		{"local dev mismatch blocked", "localhost:18088", "https://evil.example", "same-origin", true, false},
		{"malformed origin", "unix-gateway", "http://user@nas.example/path", "same-origin", false, false},
		{"no origin but cross site", "unix-gateway", "", "cross-site", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "http://"+tt.host+"/app/quarkdrive/api/v1/settings", strings.NewReader("{}"))
			if tt.origin != "" {
				r.Header.Set("Origin", tt.origin)
			}
			if tt.site != "" {
				r.Header.Set("Sec-Fetch-Site", tt.site)
			}
			server := &Server{dev: tt.dev}
			if got := server.allowWriteOrigin(r); got != tt.allowed {
				t.Fatalf("allowed=%v want=%v", got, tt.allowed)
			}
		})
	}
}

func TestServeOriginAndAdminEnforcement(t *testing.T) {
	s := &Server{root: "/app/quarkdrive", dev: false}
	mk := func(origin, site, marker, admin string) int {
		r := httptest.NewRequest(http.MethodPut, "http://internal-gateway/app/quarkdrive/api/v1/settings", strings.NewReader("{}"))
		r.Header.Set("Origin", origin)
		r.Header.Set("Sec-Fetch-Site", site)
		r.Header.Set("X-QuarkDrive-Request", marker)
		r.Header.Set("X-Trim-Isadmin", admin)
		r.Header.Set("X-Trim-Userid", "1000")
		w := httptest.NewRecorder()
		s.serve(w, r)
		return w.Code
	}
	// Missing/bad JSON is rejected only after passing the CSRF gate.
	if got := mk("https://nas.example", "same-origin", "1", "true"); got != http.StatusBadRequest {
		t.Fatalf("legitimate proxy request returned %d, want 400 (settings validation)", got)
	}
	if got := mk("https://evil.example", "cross-site", "1", "true"); got != http.StatusForbidden {
		t.Fatalf("cross site %d", got)
	}
	if got := mk("https://nas.example", "same-origin", "", "true"); got != http.StatusForbidden {
		t.Fatalf("missing marker %d", got)
	}
	if got := mk("https://nas.example", "same-origin", "1", "false"); got != http.StatusForbidden {
		t.Fatalf("non-admin %d", got)
	}
}

func TestDownloadThroughPlainHTTPGateway(t *testing.T) {
	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{root: "/app/quarkdrive", web: "../frontend", store: store}
	page := httptest.NewRequest("GET", s.root+"/", nil)
	page.Header.Set("X-Trim-Userid", "42")
	page.Header.Set("X-Trim-Isadmin", "true")
	w := httptest.NewRecorder()
	s.serve(w, page)
	match := regexp.MustCompile(`id="quarkdrive-page" content="([a-f0-9]+)"`).FindStringSubmatch(w.Body.String())
	if len(match) != 2 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing private page token")
	}
	for _, tc := range []struct {
		name, user, admin, site, token, marker string
		want                                   int
	}{
		{"same page", "42", "true", "", match[1], "1", 400},
		{"missing token", "42", "true", "", "", "1", 403},
		{"wrong user", "99", "true", "", match[1], "1", 403},
		{"cross-site", "42", "true", "cross-site", match[1], "1", 403},
		{"same-site", "42", "true", "same-site", match[1], "1", 403},
		{"non-admin", "42", "false", "", match[1], "1", 403},
		{"missing marker", "42", "true", "", match[1], "", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "http://unix-gateway"+s.root+"/api/v1/tasks", strings.NewReader("{}"))
			req.Header.Set("Origin", "http://192.168.1.10:5666")
			req.Header.Set("X-Trim-Userid", tc.user)
			req.Header.Set("X-Trim-Isadmin", tc.admin)
			req.Header.Set("Sec-Fetch-Site", tc.site)
			req.Header.Set("X-QuarkDrive-Page", tc.token)
			req.Header.Set("X-QuarkDrive-Request", tc.marker)
			w := httptest.NewRecorder()
			s.serve(w, req)
			if w.Code != tc.want || (tc.want == 400 && !strings.Contains(w.Body.String(), "未知文件来源")) {
				t.Fatalf("response %d %s", w.Code, w.Body.String())
			}
		})
	}
}
