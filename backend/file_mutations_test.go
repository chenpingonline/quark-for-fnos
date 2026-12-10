package main

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type mutationTransport func(*http.Request) (*http.Response, error)

func (f mutationTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func mutationResponse(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}
func mutationServer(t *testing.T, transport mutationTransport) *Server {
	t.Helper()
	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.setCredential("test-cookie=fixture"); err != nil {
		t.Fatal(err)
	}
	q := newQuark(store)
	q.client.Transport = transport
	engine := newEngine(store, q)
	engine.slots = make(chan struct{}, 1)
	engine.slots <- struct{}{}
	t.Cleanup(engine.stop)
	return &Server{store: store, quark: q, engine: engine, dev: true}
}
func mutate(s *Server, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "http://localhost/api/v1/"+path, strings.NewReader(body))
	req.Header.Set("X-QuarkDrive-Request", "1")
	w := httptest.NewRecorder()
	s.serve(w, req)
	return w
}
func TestDriveDeleteValidationAndTaskCompletion(t *testing.T) {
	calls := 0
	s := mutationServer(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path == "/1/clouddrive/task" {
			return mutationResponse(`{"data":{"status":2}}`), nil
		}
		var body struct {
			Action int      `json:"action_type"`
			IDs    []string `json:"filelist"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Action != 2 || len(body.IDs) != 2 || body.IDs[0] != "folder" {
			t.Fatalf("wrong deletion payload: %+v", body)
		}
		return mutationResponse(`{"data":{"task_id":"task"}}`), nil
	})
	for _, body := range []string{`{"ids":[]}`, `{"ids":["0"]}`, `{"ids":["file","../x"]}`, `{"ids":[""]}`} {
		if w := mutate(s, "files/delete", body); w.Code != 400 {
			t.Fatalf("accepted %s: %d", body, w.Code)
		}
	}
	if calls != 0 {
		t.Fatal("invalid deletion reached upstream")
	}
	_ = s.store.mutate(func(p *Persistent) error { p.TempFolderID = "folder"; return nil })
	w := mutate(s, "files/delete", `{"ids":["folder","file","file"]}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"deleted":2`) || calls != 2 {
		t.Fatalf("delete: %d %s calls=%d", w.Code, w.Body, calls)
	}
	if s.store.snapshot().TempFolderID != "" {
		t.Fatal("stale temporary folder")
	}
}
func TestDriveUploadMultipartAndCacheCleanup(t *testing.T) {
	payload := strings.Repeat("a", (1<<20)+5)
	md, sh := md5.Sum([]byte(payload)), sha1.Sum([]byte(payload))
	parts := []string{}
	signed := 0
	s := mutationServer(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "ul-test.pds.quark.cn" {
			if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "signed" {
				t.Fatal("wrong OSS credentials")
			}
			b, _ := io.ReadAll(r.Body)
			if r.Method == "PUT" {
				parts = append(parts, string(b))
				resp := mutationResponse("")
				resp.Header.Set("ETag", fmt.Sprintf(`"etag%d"`, len(parts)))
				return resp, nil
			}
			var complete ossComplete
			if err := xml.Unmarshal(b, &complete); err != nil || len(complete.Parts) != 2 {
				t.Fatalf("invalid completion: %s", b)
			}
			if r.Header.Get("x-oss-callback") == "" || r.Header.Get("Content-MD5") == "" {
				t.Fatal("missing completion headers")
			}
			return mutationResponse(`{"status":200,"code":0}`), nil
		}
		if r.Header.Get("Cookie") != "test-cookie=fixture" {
			t.Fatal("missing drive authentication")
		}
		switch r.URL.Path {
		case "/1/clouddrive/file/upload/pre":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["pdir_fid"] != "target" || body["file_name"] != "test.txt" || int64(body["size"].(float64)) != int64(len(payload)) {
				t.Fatalf("wrong pre-upload: %+v", body)
			}
			return mutationResponse(`{"data":{"task_id":"task","bucket":"ul-test","obj_key":"object","upload_id":"upload","auth_info":"auth","upload_url":"https://pds.quark.cn","callback":{"callbackUrl":"fixture"}},"metadata":{"part_size":1048576}}`), nil
		case "/1/clouddrive/file/update/hash":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["md5"] != hex.EncodeToString(md[:]) || body["sha1"] != hex.EncodeToString(sh[:]) {
				t.Fatal("incorrect hashes")
			}
			return mutationResponse(`{"data":{"finish":false}}`), nil
		case "/1/clouddrive/file/upload/auth":
			signed++
			return mutationResponse(`{"data":{"auth_key":"signed"}}`), nil
		}
		t.Fatalf("unexpected request: %s", r.URL.Path)
		return nil, nil
	})
	w := mutate(s, "files/upload?name=test.txt&parent=target", payload)
	if w.Code != 202 {
		t.Fatalf("not queued: %d %s", w.Code, w.Body)
	}
	finishUpload(t, s)
	if strings.Join(parts, "") != payload || signed != 3 {
		t.Fatalf("upload: %d %s parts=%d signed=%d", w.Code, w.Body, len(parts), signed)
	}
	cached, _ := filepath.Glob(filepath.Join(uploadCacheDir(s.store), "*.bin"))
	if len(cached) != 0 {
		t.Fatal("temporary cache not cleaned")
	}
}
func TestUploadInstantEmptyAndFailures(t *testing.T) {
	for _, mode := range []string{"instant", "error", "unsafe-host"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			s := mutationServer(t, func(r *http.Request) (*http.Response, error) {
				calls++
				if strings.HasSuffix(r.URL.Path, "/pre") {
					return mutationResponse(`{"data":{"task_id":"task","upload_url":"https://evil.example"}}`), nil
				}
				if mode == "error" {
					return nil, fmt.Errorf("offline")
				}
				return mutationResponse(fmt.Sprintf(`{"data":{"finish":%t}}`, mode == "instant")), nil
			})
			w := mutate(s, "files/upload?name=empty.txt", "")
			if w.Code != 202 || calls != 0 {
				t.Fatalf("upload blocked on cloud: %d calls=%d", w.Code, calls)
			}
			finishUpload(t, s)
			task := s.store.snapshot().Tasks[0]
			want := "FAILED"
			if mode == "instant" {
				want = "COMPLETED"
			}
			if task.Status != want || calls != 2 {
				t.Fatalf("%s calls=%d", task.Status, calls)
			}
			cached, _ := filepath.Glob(filepath.Join(uploadCacheDir(s.store), "*.bin"))
			if mode == "instant" && len(cached) != 0 {
				t.Fatal("completed cache leaked")
			}
			if mode != "instant" && len(cached) != 1 {
				t.Fatal("retry cache lost")
			}

		})
	}
}
func TestMutationGatewayAndLimits(t *testing.T) {
	s := mutationServer(t, func(r *http.Request) (*http.Response, error) { t.Fatal("unexpected upstream request"); return nil, nil })
	for _, path := range []string{"files/upload?name=../bad", "files/delete"} {
		req := httptest.NewRequest("POST", "http://localhost/api/v1/"+path, strings.NewReader("{}"))
		w := httptest.NewRecorder()
		s.serve(w, req)
		if w.Code != 403 {
			t.Fatal("missing request guard")
		}
	}
	if w := mutate(s, "files/upload?name=../bad", "x"); w.Code != 400 {
		t.Fatal("accepted unsafe name")
	}
	req := httptest.NewRequest("POST", "http://localhost/api/v1/files/upload?name=big", nil)
	req.ContentLength = maxUploadSize + 1
	req.Header.Set("X-QuarkDrive-Request", "1")
	w := httptest.NewRecorder()
	s.serve(w, req)
	if w.Code != 413 {
		t.Fatal("accepted oversized file")
	}
	s.quark.uploadMu.Lock()
	w = mutate(s, "files/upload?name=test", "x")
	s.quark.uploadMu.Unlock()
	if w.Code != 409 {
		t.Fatal("allowed simultaneous upload")
	}
}
func TestOSSRejectsFalseCompletionAndRedactsNetworkErrors(t *testing.T) {
	for _, body := range []string{"", `<Error><Code>InternalError</Code></Error>`, `{"status":500}`, `{"code":1}`, `<unexpected/>`} {
		s := mutationServer(t, func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/auth") {
				return mutationResponse(`{"data":{"auth_key":"secret"}}`), nil
			}
			return mutationResponse(body), nil
		})
		_, err := s.quark.ossUploadRequest(context.Background(), map[string]any{"task_id": "task", "bucket": "b", "obj_key": "key"}, "POST", "https://b.pds.quark.cn/key", "uploadId=secret", "application/xml", "", "", strings.NewReader("x"), 1)
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("accepted false completion or leaked secret: %v", err)
		}
	}
	s := mutationServer(t, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/auth") {
			return mutationResponse(`{"data":{"auth_key":"secret"}}`), nil
		}
		return nil, fmt.Errorf("signed URL secret")
	})
	_, err := s.quark.ossUploadRequest(context.Background(), map[string]any{}, "PUT", "https://b.pds.quark.cn/key", "uploadId=secret", "application/octet-stream", "", "", strings.NewReader("x"), 1)
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("network credential leaked")
	}
}

func TestUploadDestinationAndIncompleteBody(t *testing.T) {
	for _, bucket := range []string{"evil#", "evil?", "evil.com", "evil@", "-bad", "bad-", ""} {
		if validUploadBucket(bucket) {
			t.Fatalf("accepted unsafe bucket %q", bucket)
		}
	}
	if !validUploadBucket("ul-zb") {
		t.Fatal("rejected Quark bucket")
	}
	s := mutationServer(t, func(r *http.Request) (*http.Response, error) {
		t.Fatal("incomplete upload reached upstream")
		return nil, nil
	})
	req := httptest.NewRequest("POST", "http://localhost/api/v1/files/upload?name=test", strings.NewReader("partial"))
	req.ContentLength = 100
	req.Header.Set("X-QuarkDrive-Request", "1")
	w := httptest.NewRecorder()
	s.serve(w, req)
	if w.Code != 400 {
		t.Fatalf("accepted incomplete body: %d", w.Code)
	}
	cached, _ := filepath.Glob(filepath.Join(uploadCacheDir(s.store), "*.bin"))
	if len(cached) != 0 {
		t.Fatal("incomplete cache leaked")
	}
	_ = s.store.setCredential("")
	if w := mutate(s, "files/upload?name=test", "x"); w.Code != 401 {
		t.Fatalf("accepted logged-out upload: %d", w.Code)
	}
}

func finishUpload(t *testing.T, s *Server) {
	t.Helper()
	tasks := s.store.snapshot().Tasks
	if len(tasks) != 1 {
		t.Fatalf("tasks=%d", len(tasks))
	}
	s.engine.mu.Lock()
	running := s.engine.running[tasks[0].ID]
	s.engine.mu.Unlock()
	if running == nil {
		t.Fatal("upload not scheduled")
	}
	<-s.engine.slots
	select {
	case <-running.done:
	case <-time.After(5 * time.Second):
		t.Fatal("upload did not finish")
	}
}

func TestUploadSurvivesRequestAndRestart(t *testing.T) {
	s := mutationServer(t, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/pre") {
			return mutationResponse(`{"data":{"task_id":"task"}}`), nil
		}
		return mutationResponse(`{"data":{"finish":true}}`), nil
	})
	w := mutate(s, "files/upload?name=background.txt&parent=folder", "background payload")
	if w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	s.engine.stop() // Simulates service stopping while the durable upload is queued.
	restarted, err := newStore(filepath.Dir(s.store.path))
	if err != nil {
		t.Fatal(err)
	}
	q := newQuark(restarted)
	q.client.Transport = s.quark.client.Transport
	e := newEngine(restarted, q)
	defer e.stop()
	e.start()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		task := restarted.snapshot().Tasks[0]
		if task.Status == "COMPLETED" {
			path, _ := uploadCachePath(restarted, task.ID)
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				time.Sleep(time.Millisecond)
				continue
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("restarted upload did not complete")
}

func TestFailedUploadRetryAndCleanup(t *testing.T) {
	fail := true
	s := mutationServer(t, func(r *http.Request) (*http.Response, error) {
		if fail {
			return nil, fmt.Errorf("offline")
		}
		if strings.HasSuffix(r.URL.Path, "/pre") {
			return mutationResponse(`{"data":{"task_id":"task"}}`), nil
		}
		return mutationResponse(`{"data":{"finish":true}}`), nil
	})
	w := mutate(s, "files/upload?name=retry.txt", "retry data")
	if w.Code != 202 {
		t.Fatal(w.Body)
	}
	finishUpload(t, s)
	task := s.store.snapshot().Tasks[0]
	if task.Status != "FAILED" {
		t.Fatal(task.Status)
	}
	fail = false
	s.engine.slots <- struct{}{}
	w = mutate(s, "tasks/"+task.ID+"/retry", "")
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	finishUpload(t, s)
	if s.store.task(task.ID).Status != "COMPLETED" {
		t.Fatal("retry failed")
	}
	result, err := s.engine.cleanupTasks([]string{task.ID}, true, nil)
	if err != nil || result.Removed != 1 {
		t.Fatalf("upload cleanup must not require download grants: %+v %v", result, err)
	}
}

func TestUploadPauseKeepsCacheAndResumeUsesIt(t *testing.T) {
	entered := make(chan struct{}, 1)
	var resume atomic.Bool
	s := mutationServer(t, func(r *http.Request) (*http.Response, error) {
		if !resume.Load() {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		if strings.HasSuffix(r.URL.Path, "/pre") {
			return mutationResponse(`{"data":{"task_id":"task"}}`), nil
		}
		return mutationResponse(`{"data":{"finish":true}}`), nil
	})
	w := mutate(s, "files/upload?name=pause.txt", "pause data")
	if w.Code != 202 {
		t.Fatal(w.Body)
	}
	task := s.store.snapshot().Tasks[0]
	<-s.engine.slots
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("upload did not start")
	}
	if err := s.engine.pause(task.ID); err != nil {
		t.Fatal(err)
	}
	if s.store.task(task.ID).Status != "PAUSED" {
		t.Fatal("pause lost")
	}
	path, _ := uploadCachePath(s.store, task.ID)
	if _, err := os.Stat(path); err != nil {
		t.Fatal("pause lost cache")
	}
	resume.Store(true)
	s.engine.slots <- struct{}{}
	w = mutate(s, "tasks/"+task.ID+"/resume", "")
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	finishUpload(t, s)
	if s.store.task(task.ID).Status != "COMPLETED" {
		t.Fatal("resume failed")
	}
}
func TestUploadCachePruningAndFailedRecordCleanup(t *testing.T) {
	s := mutationServer(t, func(r *http.Request) (*http.Response, error) { return nil, fmt.Errorf("offline") })
	if w := mutate(s, "files/upload?name=failed.txt", "keep me"); w.Code != 202 {
		t.Fatal(w.Body)
	}
	finishUpload(t, s)
	task := s.store.snapshot().Tasks[0]
	path, _ := uploadCachePath(s.store, task.ID)
	orphan := filepath.Join(uploadCacheDir(s.store), makeID()+".bin")
	partial := filepath.Join(uploadCacheDir(s.store), ".receiving-interrupted")
	for _, p := range []string{orphan, partial} {
		if err := os.WriteFile(p, []byte("orphan"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s.engine.pruneUploadCache()
	if _, err := os.Stat(path); err != nil {
		t.Fatal("pruning lost retry cache")
	}
	for _, p := range []string{orphan, partial} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal("orphan retained")
		}
	}
	result, err := s.engine.cleanupTasks([]string{task.ID}, false, nil)
	if err != nil || result.Removed != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("failed upload cleanup left cache")
	}
}

func TestUploadOutlivesBrowserRequest(t *testing.T) {
	s := mutationServer(t, func(r *http.Request) (*http.Response, error) {
		if err := r.Context().Err(); err != nil {
			t.Error("worker inherited browser cancellation")
		}
		if strings.HasSuffix(r.URL.Path, "/pre") {
			return mutationResponse(`{"data":{"task_id":"task"}}`), nil
		}
		return mutationResponse(`{"data":{"finish":true}}`), nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest("POST", "http://localhost/api/v1/files/upload?name=detached.txt", strings.NewReader("durable bytes")).WithContext(ctx)
	request.Header.Set("X-QuarkDrive-Request", "1")
	response := httptest.NewRecorder()
	s.serve(response, request)
	if response.Code != 202 {
		t.Fatal(response.Body)
	}
	cancel() // Browser connection ends while cloud worker is still queued.
	finishUpload(t, s)
	if s.store.snapshot().Tasks[0].Status != "COMPLETED" {
		t.Fatal("browser cancellation stopped background task")
	}
}
