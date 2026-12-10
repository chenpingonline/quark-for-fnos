package update

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

const StateDir = "/var/lib/quarkdrive-updater"
const Socket = "/run/quarkdrive-updater/control.sock"
const Unit = "quarkdrive-update-worker"

type Status struct {
	Stage     string `json:"stage"`
	Target    string `json:"target,omitempty"`
	Progress  int    `json:"progress"`
	Message   string `json:"message,omitempty"`
	TaskID    string `json:"taskId,omitempty"`
	Uncertain bool   `json:"uncertain"`
	Updated   int64  `json:"updated"`
}

func (s Status) Active() bool {
	return s.Stage == "queued" || s.Stage == "downloading" || s.Stage == "verifying" || s.Stage == "installing" || s.Stage == "restarting"
}
func Read(dir string) (Status, error) {
	var s Status
	b, e := os.ReadFile(filepath.Join(dir, "status.json"))
	if os.IsNotExist(e) {
		return Status{Stage: "idle"}, nil
	}
	if e != nil {
		return s, e
	}
	e = json.Unmarshal(b, &s)
	return s, e
}
func Save(dir string, s Status) error {
	s.Updated = time.Now().UnixMilli()
	b, e := json.Marshal(s)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".status-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	if e = os.Rename(f.Name(), filepath.Join(dir, "status.json")); e != nil {
		return e
	}
	directory, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer directory.Close()
	return directory.Sync()
}
func Lock(dir string) (func(), error) {
	f, e := os.OpenFile(filepath.Join(dir, "worker.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		f.Close()
		return nil, errors.New("已有更新任务正在执行")
	}
	return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); f.Close() }, nil
}
func Download(ctx context.Context, c *http.Client, a Asset, file string, progress func(int64)) error {
	r, e := http.NewRequestWithContext(ctx, "GET", a.URL, nil)
	if e != nil {
		return e
	}
	res, e := c.Do(r)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return errors.New("下载更新包失败")
	}
	if res.ContentLength >= 0 && res.ContentLength != a.Size {
		return errors.New("下载包大小与发布信息不符")
	}
	f, e := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	reader := io.LimitReader(res.Body, a.Size+1)
	buf := make([]byte, 64<<10)
	var total int64
	for {
		n, err := reader.Read(buf)
		if n > 0 {
			if _, e = f.Write(buf[:n]); e != nil {
				return e
			}
			total += int64(n)
			progress(total)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if total != a.Size {
		return errors.New("更新包下载不完整或超出限制")
	}
	return f.Sync()
}
func Run(target string) (result error) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return errors.New("升级进程只能在飞牛设备运行")
	}
	unlock, e := Lock(StateDir)
	if e != nil {
		return e
	}
	defer unlock()
	s := Status{Stage: "queued", Target: target}
	save := func(stage string, p int) error { s.Stage = stage; s.Progress = p; return Save(StateDir, s) }
	defer func() {
		if result != nil {
			s.Stage = "error"
			s.Message = result.Error()
			s.Uncertain = errors.Is(result, ErrUncertain)
			_ = Save(StateDir, s)
		}
	}()
	current, e := Installed()
	if e != nil {
		return e
	}
	if !Newer(target, current) {
		return errors.New("目标版本必须高于已安装版本")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	client := Client()
	defer client.CloseIdleConnections()
	a, e := Resolve(ctx, client, target, runtime.GOARCH)
	if e != nil {
		return e
	}
	file := filepath.Join(StateDir, "package.fpk")
	if e = os.Remove(file); e != nil && !os.IsNotExist(e) {
		return e
	}
	defer func() {
		if !errors.Is(result, ErrUncertain) {
			_ = os.Remove(file)
		}
	}()
	if e = save("downloading", 0); e != nil {
		return e
	}
	last := time.Time{}
	if e = Download(ctx, client, a, file, func(n int64) {
		if time.Since(last) > 500*time.Millisecond {
			_ = save("downloading", int(n*80/a.Size))
			last = time.Now()
		}
	}); e != nil {
		return e
	}
	if e = save("verifying", 82); e != nil {
		return e
	}
	if e = Verify(file, a.Digest, target, runtime.GOARCH); e != nil {
		return e
	}
	center := &Center{Client: UnixClient(CenterSocket), Interval: time.Second, Installed: Installed}
	defer center.Client.CloseIdleConnections()
	if e = save("installing", 88); e != nil {
		return e
	}
	e = center.Upgrade(ctx, file, target, func(id string) error { s.TaskID = id; s.Uncertain = true; return Save(StateDir, s) })
	if e != nil {
		return e
	}
	s.Uncertain = false
	if e = save("restarting", 95); e != nil {
		return e
	}
	health := UnixClient(HealthSocket)
	defer health.CloseIdleConnections()
	ready, cancelReady := context.WithTimeout(ctx, 90*time.Second)
	defer cancelReady()
	for {
		if Healthy(ready, health, target) == nil {
			v, e := Installed()
			if e == nil && v == target {
				return save("success", 100)
			}
		}
		if wait(ready, time.Second) != nil {
			return errors.New("新版本未恢复运行，请在飞牛应用中心启动并检查")
		}
	}
}
