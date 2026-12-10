package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDownloadLocationsExcludePackagePaths(t *testing.T) {
	t.Setenv("TRIM_API_TOKEN", "")
	t.Setenv("TRIM_DATA_SHARE_PATHS", "/vol1/@appshare/quarkdrive/downloads")
	t.Setenv("QUARKDRIVE_DOWNLOAD_DIR", "/vol1/@appshare/quarkdrive/downloads")
	t.Setenv("TRIM_DATA_ACCESSIBLE_PATHS", "relative:/vol1/1000/下载:/vol1/1000/下载/../下载:/vol1/@appshare/quarkdrive/downloads:/vol1/@appdata/quarkdrive")
	if got := authorizedLocations(false); !reflect.DeepEqual(got, []string{"/vol1/1000/下载"}) {
		t.Fatalf("unexpected choices: %v", got)
	}
	t.Setenv("TRIM_DATA_ACCESSIBLE_PATHS", "")
	if got := authorizedLocations(false); len(got) != 0 {
		t.Fatalf("package share became a grant: %v", got)
	}
}

func TestDownloadLocationsExcludeApplicationSymlink(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "@appshare", "quarkdrive")
	if err := os.MkdirAll(app, 0750); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(app, alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRIM_API_TOKEN", "")
	t.Setenv("TRIM_DATA_ACCESSIBLE_PATHS", alias)
	if got := authorizedLocations(false); len(got) != 0 {
		t.Fatalf("application alias was offered: %v", got)
	}
}

func TestDownloadLocationsTrackLiveGrantsAndFailClosed(t *testing.T) {
	paths := []string{"/vol1/1000/下载"}
	failed := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing API authentication")
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["req"] != "trim.file.getSharedAccessibleFolders" || body["appName"] != "quarkdrive" {
			t.Error("wrong authorization query")
		}
		if failed {
			w.WriteHeader(503)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"paths": paths}})
	}))
	defer server.Close()
	old := authorizationClient
	authorizationClient = &http.Client{Transport: authorizationRoundTripper{server.URL}}
	t.Cleanup(func() { authorizationClient = old })
	t.Setenv("TRIM_API_TOKEN", "test-token")
	t.Setenv("TRIM_DATA_ACCESSIBLE_PATHS", "/stale")
	t.Setenv("QUARKDRIVE_DOWNLOAD_DIR", "")
	t.Setenv("TRIM_DATA_SHARE_PATHS", "")
	if got := authorizedLocations(false); !reflect.DeepEqual(got, paths) {
		t.Fatalf("live grants not used: %v", got)
	}
	paths = []string{}
	if got := authorizedLocations(false); len(got) != 0 {
		t.Fatalf("revoked grant restored: %v", got)
	}
	failed = true
	if _, err := readAuthorizedLocations(false); err == nil {
		t.Fatal("API failure was hidden")
	}
	if got := authorizedLocations(false); len(got) != 0 {
		t.Fatal("API failure restored stale grants")
	}
}

type authorizationRoundTripper struct{ target string }

func (tr authorizationRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	u := *r.URL
	clone.URL = &u
	clone.URL.Scheme = "http"
	clone.URL.Host = strings.TrimPrefix(tr.target, "http://")
	return http.DefaultTransport.RoundTrip(clone)
}

func TestCreateDownloadRejectsPreviouslySavedApplicationDirectory(t *testing.T) {
	t.Setenv("TRIM_API_TOKEN", "")
	t.Setenv("TRIM_DATA_ACCESSIBLE_PATHS", "/vol1/1000/下载")
	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store.state.Settings.DownloadDir = "/vol1/@appshare/quarkdrive/downloads"
	s := &Server{store: store}
	w := httptest.NewRecorder()
	s.createTasks(w, httptest.NewRequest("POST", "/api/v1/tasks", strings.NewReader(`{"source_kind":"personal","selected":[{"id":"file","name":"file.txt"}]}`)))
	if w.Code != 400 {
		t.Fatalf("old app destination accepted: %d %s", w.Code, w.Body.String())
	}
}
