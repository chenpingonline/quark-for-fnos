package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"quarkdrive/backend/internal/update"
	"runtime"
	"sync"
	"time"
)

var releaseChecks struct {
	sync.Mutex
	info    update.Info
	checked time.Time
}
var updateHTTP = update.Client()
var updaterHTTP = update.UnixClient(update.Socket)

func (s *Server) appUpdate(w http.ResponseWriter, r *http.Request, sub string) {
	if sub == "app/check-update" && r.Method == "POST" {
		releaseChecks.Lock()
		defer releaseChecks.Unlock()
		if time.Since(releaseChecks.checked) < time.Minute {
			reply(w, 200, releaseChecks.info)
			return
		}
		info, e := update.Check(r.Context(), updateHTTP, appVersion, runtime.GOARCH)
		if e != nil {
			errorReply(w, 502, e)
			return
		}
		releaseChecks.info = info
		releaseChecks.checked = time.Now()
		reply(w, 200, info)
		return
	}
	if sub == "app/update-status" && r.Method == "GET" {
		if s.dev || runtime.GOOS != "linux" {
			reply(w, 200, map[string]any{"supported": false, "reason": "应用内升级仅支持安装新版 FPK 后的飞牛环境", "status": update.Status{Stage: "idle"}})
			return
		}
		out, e := updaterRequest(r, "GET", "/status", nil)
		if e != nil {
			reply(w, 200, map[string]any{"supported": false, "reason": "应用内升级服务不可用，请在飞牛应用中心手动更新", "status": update.Status{Stage: "idle"}})
			return
		}
		reply(w, 200, map[string]any{"supported": true, "status": json.RawMessage(out)})
		return
	}
	if sub == "app/update" && r.Method == "POST" {
		if s.dev || runtime.GOOS != "linux" {
			errorReply(w, 409, errors.New("当前环境不支持应用内升级"))
			return
		}
		var in struct {
			Version string `json:"version"`
		}
		if e := decode(r, &in); e != nil {
			errorReply(w, 400, e)
			return
		}
		if !update.Newer(in.Version, appVersion) {
			errorReply(w, 400, errors.New("目标版本必须高于当前版本"))
			return
		}
		body, _ := json.Marshal(in)
		out, e := updaterRequest(r, "POST", "/start", body)
		if e != nil {
			code := 409
			if errors.Is(e, update.ErrUncertain) {
				code = 503
			}
			errorReply(w, code, e)
			return
		}
		reply(w, 202, json.RawMessage(out))
		return
	}
	http.NotFound(w, r)
}
func updaterRequest(parent *http.Request, method, path string, body []byte) ([]byte, error) {
	r, e := http.NewRequestWithContext(parent.Context(), method, "http://localhost"+path, bytes.NewReader(body))
	if e != nil {
		return nil, e
	}
	r.Header.Set("Content-Type", "application/json")
	res, e := updaterHTTP.Do(r)
	if e != nil {
		return nil, update.ErrUncertain
	}
	defer res.Body.Close()
	b, e := io.ReadAll(io.LimitReader(res.Body, 65537))
	if e != nil || len(b) > 65536 || !json.Valid(b) {
		return nil, update.ErrUncertain
	}
	if res.StatusCode >= 500 {
		return nil, update.ErrUncertain
	}
	if res.StatusCode >= 300 {
		var out struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(b, &out)
		if out.Error == "" {
			out.Error = "升级请求失败"
		}
		return nil, errors.New(out.Error)
	}
	return b, nil
}
