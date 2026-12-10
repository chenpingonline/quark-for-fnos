// quarkdrive-updater exposes only status and a version-only upgrade request on
// a root-owned Unix socket. It never accepts shell commands, paths or URLs.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"quarkdrive/backend/internal/update"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"
)

func secureDir(path string, mode os.FileMode) error {
	if e := os.Mkdir(path, mode); e != nil && !os.IsExist(e) {
		return e
	}
	s, e := os.Lstat(path)
	if e != nil {
		return e
	}
	st, ok := s.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != 0 || !s.IsDir() || s.Mode()&os.ModeSymlink != 0 || s.Mode().Perm()&0022 != 0 {
		return errors.New("升级工作目录权限不安全")
	}
	return os.Chmod(path, mode)
}
func systemState() (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	e := exec.CommandContext(ctx, "/usr/bin/systemctl", "is-active", "--quiet", update.Unit+".service").Run()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if e == nil {
		return true, nil
	}
	var code *exec.ExitError
	if errors.As(e, &code) && (code.ExitCode() == 3 || code.ExitCode() == 4) {
		return false, nil
	}
	return false, e
}
func snapshot() (update.Status, error) {
	s, e := update.Read(update.StateDir)
	if e != nil {
		return s, e
	}
	current, e := update.Installed()
	if e != nil {
		return s, e
	}
	if !s.Active() && s.Target != "" && (current == s.Target || update.Newer(current, s.Target)) {
		if s.Uncertain && current == s.Target {
			h := update.UnixClient(update.HealthSocket)
			defer h.CloseIdleConnections()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if update.Healthy(ctx, h, current) != nil {
				return s, nil
			}
			s.Stage = "success"
			s.Progress = 100
			s.Uncertain = false
			s.Message = ""
		} else if s.Stage == "error" || update.Newer(current, s.Target) {
			s = update.Status{Stage: "idle"}
		}
		e = update.Save(update.StateDir, s)
	}
	if s.Active() && time.Since(time.UnixMilli(s.Updated)) > time.Minute {
		active, err := systemState()
		if err != nil {
			return s, err
		}
		if !active {
			s.Uncertain = s.Uncertain || s.Stage == "installing" || s.TaskID != ""
			s.Stage = "error"
			s.Message = "更新进程已中断，请在应用中心检查状态"
			e = update.Save(update.StateDir, s)
		}
	}
	return s, e
}
func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func main() {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		log.Fatal("updater requires root on fnOS")
	}
	_ = os.Setenv("PATH", "/usr/sbin:/usr/bin:/sbin:/bin")
	if e := secureDir(update.StateDir, 0700); e != nil {
		log.Fatal(e)
	}
	if len(os.Args) == 3 && os.Args[1] == "worker" {
		if _, e := update.Version(os.Args[2]); e != nil {
			log.Fatal(e)
		}
		if e := update.Run(os.Args[2]); e != nil {
			log.Fatal(e)
		}
		return
	}
	if len(os.Args) != 1 {
		log.Fatal("invalid updater arguments")
	}
	if e := secureDir("/run/quarkdrive-updater", 0750); e != nil {
		log.Fatal(e)
	}
	group, e := user.LookupGroup("quarkdrive")
	if e != nil {
		log.Fatal(e)
	}
	gid, e := strconv.Atoi(group.Gid)
	if e != nil {
		log.Fatal(e)
	}
	if e = os.Chown("/run/quarkdrive-updater", 0, gid); e != nil {
		log.Fatal(e)
	}
	_ = os.Remove(update.Socket)
	listener, e := net.Listen("unix", update.Socket)
	if e != nil {
		log.Fatal(e)
	}
	defer listener.Close()
	if e = os.Chown(update.Socket, 0, gid); e != nil {
		log.Fatal(e)
	}
	if e = os.Chmod(update.Socket, 0660); e != nil {
		log.Fatal(e)
	}
	var mu sync.Mutex
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		fail := func(e error) { respond(w, 409, map[string]string{"error": e.Error()}) }
		if r.URL.Path == "/status" && r.Method == "GET" {
			s, e := snapshot()
			if e != nil {
				fail(e)
				return
			}
			respond(w, 200, s)
			return
		}
		if r.URL.Path != "/start" || r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		var in struct {
			Version string `json:"version"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if e := decoder.Decode(&in); e != nil {
			fail(e)
			return
		}
		var extra any
		if decoder.Decode(&extra) != io.EOF {
			fail(errors.New("请求包含额外数据"))
			return
		}
		target, e := update.Version(in.Version)
		if e != nil {
			fail(e)
			return
		}
		current, e := update.Installed()
		if e != nil {
			fail(e)
			return
		}
		if !update.Newer(target, current) {
			fail(errors.New("目标版本必须高于当前版本"))
			return
		}
		s, e := snapshot()
		if e != nil {
			fail(e)
			return
		}
		if s.Active() || s.Uncertain {
			fail(errors.New("已有更新尚未结束或结果待确认"))
			return
		}
		active, e := systemState()
		if e != nil || active {
			fail(errors.New("无法启动：更新进程仍在运行或状态不可确认"))
			return
		}
		// Snapshot only this root-owned executable, never a caller-supplied file.
		source, e := os.Executable()
		if e != nil {
			fail(e)
			return
		}
		f, e := os.Open(source)
		if e != nil {
			fail(e)
			return
		}
		defer f.Close()
		st, e := f.Stat()
		if e != nil {
			fail(e)
			return
		}
		owner, ok := st.Sys().(*syscall.Stat_t)
		if !ok || owner.Uid != 0 || st.Mode().Perm()&0022 != 0 {
			fail(errors.New("升级程序必须由 root 拥有且不可被其他用户修改"))
			return
		}
		tmp, e := os.CreateTemp(update.StateDir, ".worker-")
		if e != nil {
			fail(e)
			return
		}
		defer os.Remove(tmp.Name())
		_, e = io.Copy(tmp, f)
		if e == nil {
			e = tmp.Chmod(0700)
		}
		if e == nil {
			e = tmp.Sync()
		}
		closeErr := tmp.Close()
		if e == nil {
			e = closeErr
		}
		if e != nil {
			fail(e)
			return
		}
		worker := filepath.Join(update.StateDir, "worker")
		if e = os.Rename(tmp.Name(), worker); e != nil {
			fail(e)
			return
		}
		s = update.Status{Stage: "queued", Target: target}
		if e = update.Save(update.StateDir, s); e != nil {
			fail(e)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--collect", "--unit="+update.Unit, "--property=Type=exec", "--property=RuntimeMaxSec=1800", "--property=UMask=0077", "--", worker, "worker", target)
		if e = cmd.Run(); e != nil {
			// The systemd request may have been accepted before the reply was
			// lost. Never overwrite state already written by that worker.
			// snapshot reconciles a stale queued state once the unit is inactive.
			respond(w, 503, map[string]string{"error": "升级进程启动结果尚未确认，请等待状态刷新"})
			return
		}
		respond(w, 202, s)
	})
	server := http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, MaxHeaderBytes: 8192}
	log.Fatal(server.Serve(listener))
}
