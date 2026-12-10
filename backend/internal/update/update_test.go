package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVersions(t *testing.T) {
	for _, v := range []string{"1.2", "1.2.3;whoami", "01.2.3", "1.2.99999999999999", "../1.2.3"} {
		if _, e := Version(v); e == nil {
			t.Fatalf("accepted %q", v)
		}
	}
	if !Newer("v0.1.20", "0.1.19") || Newer("0.1.9", "0.1.19") || Newer("0.1.19", "0.1.19") {
		t.Fatal("bad version ordering")
	}
}
func TestFixedReleaseAsset(t *testing.T) {
	a := Asset{Name: "QuarkDrive_0.1.20_x86_64.fpk", URL: "https://github.com/" + Repository + "/releases/download/v0.1.20/QuarkDrive_0.1.20_x86_64.fpk", Size: 100, Digest: "sha256:" + strings.Repeat("a", 64)}
	r := Release{Tag: "v0.1.20", Preview: true, Assets: []Asset{a}}
	if _, e := Select(r, "amd64"); e != nil {
		t.Fatal(e)
	}
	if _, e := Select(r, "arm64"); e == nil {
		t.Fatal("wrong architecture accepted")
	}
	for _, bad := range []string{"http://github.com/a", "https://github.com.attacker.invalid/a", "https://github.com/other/repo/releases/download/v0.1.20/a", "https://127.0.0.1/a"} {
		r.Assets[0].URL = bad
		if _, e := Select(r, "amd64"); e == nil {
			t.Fatal("bad URL accepted")
		}
	}
	r.Assets[0] = a
	r.Assets[0].Digest = ""
	if _, e := Select(r, "amd64"); e == nil {
		t.Fatal("missing checksum accepted")
	}
}
func archive(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tr := tar.NewWriter(gz)
	for n, data := range files {
		if e := tr.WriteHeader(&tar.Header{Name: n, Mode: 0755, Size: int64(len(data))}); e != nil {
			t.Fatal(e)
		}
		tr.Write(data)
	}
	tr.Close()
	gz.Close()
	return b.Bytes()
}
func packageFixture(t *testing.T, app, platform string, machine byte) []byte {
	elf := make([]byte, 20)
	copy(elf, []byte("\x7fELF\x02\x01"))
	elf[18] = machine
	payload := archive(t, map[string][]byte{"bin/quarkdrive": elf})
	sum := md5.Sum(payload)
	m := fmt.Sprintf("appname=%s\nversion=0.1.20\nplatform=%s\nchecksum=%x\n", app, platform, sum)
	return archive(t, map[string][]byte{"manifest": []byte(m), "app.tgz": payload})
}
func TestPackageValidation(t *testing.T) {
	for _, tc := range []struct {
		app, platform string
		machine       byte
		valid         bool
	}{{App, "x86", 62, true}, {"other", "x86", 62, false}, {App, "arm", 183, false}, {App, "all", 62, false}, {App, "x86", 183, false}} {
		b := packageFixture(t, tc.app, tc.platform, tc.machine)
		file := filepath.Join(t.TempDir(), "test.fpk")
		os.WriteFile(file, b, 0600)
		sum := sha256.Sum256(b)
		e := Verify(file, "sha256:"+hex.EncodeToString(sum[:]), "0.1.20", "amd64")
		if (e == nil) != tc.valid {
			t.Fatalf("%+v: %v", tc, e)
		}
		if Verify(file, "sha256:"+strings.Repeat("0", 64), "0.1.20", "amd64") == nil {
			t.Fatal("tamper accepted")
		}
	}
}
func TestCenterUsesParsedTypeAndExistingVolume(t *testing.T) {
	mutated := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input map[string]any
		json.NewDecoder(r.Body).Decode(&input)
		out := any(map[string]any{})
		switch r.URL.Path {
		case "/rpc/v1/download/task":
			out = map[string]string{"downloadTaskId": "d1"}
		case "/rpc/v1/download/status":
			out = map[string]any{"status": 2, "appName": App, "version": "0.1.20", "packageType": "path", "installed": true}
		case "/rpc/v1/update/info":
			if input["packageType"] != "path" {
				t.Error("wrong parsed type")
			}
			out = map[string]any{"constraint": map[string]bool{"isSystemVersionMatch": true}, "wizardInfo": map[string]any{"installedVolumeID": 3, "hasWizard": false}}
		case "/rpc/v1/update/task":
			mutated = true
			p := input["systemParameters"].(map[string]any)
			if p["installVolumeID"] != float64(3) {
				t.Error("changed installation volume")
			}
			out = map[string]string{"taskId": "u1"}
		case "/rpc/v1/common/status":
			out = map[string]int{"status": 2}
		default:
			t.Error(r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": out})
	}))
	defer server.Close()
	c := Center{Client: rewriteClient(server.URL), Interval: time.Millisecond, Installed: func() (string, error) { return "0.1.20", nil }}
	var records []string
	if e := c.Upgrade(context.Background(), "/private/update.fpk", "0.1.20", func(id string) error { records = append(records, id); return nil }); e != nil {
		t.Fatal(e)
	}
	if !mutated || len(records) != 2 || records[0] != "" || records[1] != "u1" {
		t.Fatal(records)
	}
}

type rewriteTransport struct{ base string }

func (t rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r.URL.Scheme = "http"
	r.URL.Host = strings.TrimPrefix(t.base, "http://")
	return http.DefaultTransport.RoundTrip(r)
}
func rewriteClient(base string) *http.Client { return &http.Client{Transport: rewriteTransport{base}} }
func TestHealthRequiresTargetVersion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Trim-Isadmin") != "true" {
			t.Error("missing gateway header")
		}
		fmt.Fprint(w, `{"ok":true,"version":"0.1.19"}`)
	}))
	defer server.Close()
	if Healthy(context.Background(), rewriteClient(server.URL), "0.1.20") == nil {
		t.Fatal("old version treated as success")
	}
}
func TestLockAndPersist(t *testing.T) {
	dir := t.TempDir()
	unlock, e := Lock(dir)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := Lock(dir); e == nil {
		t.Fatal("parallel worker admitted")
	}
	unlock()
	s := Status{Stage: "installing", Target: "0.1.20", Uncertain: true}
	if e = Save(dir, s); e != nil {
		t.Fatal(e)
	}
	got, e := Read(dir)
	if e != nil || !got.Active() || !got.Uncertain || got.Updated == 0 {
		t.Fatal(got, e)
	}
}

func TestCenterFailsClosed(t *testing.T) {
	for _, mode := range []string{"wrong-app", "wizard", "license", "constraint", "volume", "scope", "relation", "lost-task", "rejected", "old-installed"} {
		t.Run(mode, func(t *testing.T) {
			mutations := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var out any
				code := 0
				switch r.URL.Path {
				case "/rpc/v1/download/task":
					out = map[string]string{"downloadTaskId": "d"}
				case "/rpc/v1/download/status":
					app := App
					if mode == "wrong-app" {
						app = "other"
					}
					out = map[string]any{"status": 2, "appName": app, "version": "0.1.20", "packageType": "path", "installed": true}
				case "/rpc/v1/update/info":
					volume := 3
					if mode == "volume" {
						volume = 0
					}
					scopes := []string{}
					if mode == "scope" {
						scopes = []string{"trim.admin"}
					}
					relation := map[string]any{}
					if mode == "relation" {
						relation["install"] = []string{"other"}
					}
					out = map[string]any{"constraint": map[string]bool{"isSystemVersionMatch": mode != "constraint"}, "wizardInfo": map[string]any{"installedVolumeID": volume, "hasWizard": mode == "wizard", "hasLicense": mode == "license", "apiScope": scopes}, "relation": relation}
				case "/rpc/v1/update/task":
					mutations++
					if mode == "lost-task" {
						w.WriteHeader(502)
						return
					}
					if mode == "rejected" {
						code = 10236
					}
					out = map[string]string{"taskId": "u"}
				case "/rpc/v1/common/status":
					out = map[string]int{"status": 2}
				default:
					t.Error(r.URL.Path)
				}
				json.NewEncoder(w).Encode(map[string]any{"code": code, "data": out})
			}))
			defer server.Close()
			c := Center{Client: rewriteClient(server.URL), Interval: time.Millisecond, Installed: func() (string, error) { return "0.1.19", nil }}
			err := c.Upgrade(context.Background(), "/private/package.fpk", "0.1.20", func(string) error { return nil })
			if err == nil {
				t.Fatal("unsafe update accepted")
			}
			wantUncertain := mode == "lost-task" || mode == "old-installed"
			if errors.Is(err, ErrUncertain) != wantUncertain {
				t.Fatal(err)
			}
			wantMutations := 0
			if wantUncertain || mode == "rejected" {
				wantMutations = 1
			}
			if mutations != wantMutations {
				t.Fatalf("mutations %d, want %d", mutations, wantMutations)
			}
		})
	}
}

func TestArchivePathsAndLinks(t *testing.T) {
	for _, h := range []*tar.Header{
		{Name: "../escape", Typeflag: tar.TypeReg}, {Name: "/absolute", Typeflag: tar.TypeReg},
		{Name: "bin/../quarkdrive", Typeflag: tar.TypeReg}, {Name: "bin/quarkdrive", Typeflag: tar.TypeSymlink},
		{Name: "bin/quarkdrive", Typeflag: tar.TypeLink}, {Name: "fifo", Typeflag: tar.TypeFifo},
	} {
		if safeEntry(h, map[string]bool{}) == nil {
			t.Fatalf("accepted %+v", h)
		}
	}
	seen := map[string]bool{}
	if safeEntry(&tar.Header{Name: "manifest", Typeflag: tar.TypeReg}, seen) != nil {
		t.Fatal("normal path")
	}
	if safeEntry(&tar.Header{Name: "./manifest", Typeflag: tar.TypeReg}, seen) == nil {
		t.Fatal("duplicate accepted")
	}
}
