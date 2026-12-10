package update

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"
)

const CenterSocket = "/var/run/com.trim.app.center.sock"
const HealthSocket = "/var/apps/quarkdrive/target/app.sock"

var ErrUncertain = errors.New("升级结果尚未确认，请到飞牛应用中心检查，勿重复提交")

type Center struct {
	Client    *http.Client
	Interval  time.Duration
	Installed func() (string, error)
}

func UnixClient(socket string) *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
	}}, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("本机接口不允许重定向") }}
}
func Installed() (string, error) {
	b, e := os.ReadFile("/var/apps/quarkdrive/manifest")
	if e != nil {
		return "", e
	}
	m, e := Manifest(b)
	if e != nil || m["appname"] != App {
		return "", errors.New("无法确认已安装应用身份")
	}
	return Version(m["version"])
}

type rejection struct {
	Code    int
	Message string
}

func (e *rejection) Error() string {
	return fmt.Sprintf("应用中心错误 %d：%s", e.Code, e.Message)
}
func (c *Center) call(ctx context.Context, route string, input, out any) error {
	b, e := json.Marshal(input)
	if e != nil {
		return e
	}
	r, e := http.NewRequestWithContext(ctx, "POST", "http://localhost/rpc/v1/"+route, bytes.NewReader(b))
	if e != nil {
		return e
	}
	r.Header.Set("Content-Type", "application/json")
	res, e := c.Client.Do(r)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("应用中心 HTTP %d", res.StatusCode)
	}
	var env struct {
		Code    *int            `json:"code"`
		Message string          `json:"msg"`
		Data    json.RawMessage `json:"data"`
	}
	if e = json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&env); e != nil {
		return e
	}
	if env.Code == nil {
		return errors.New("应用中心缺少状态码")
	}
	if *env.Code != 0 {
		return &rejection{*env.Code, env.Message}
	}
	if out != nil {
		if len(env.Data) == 0 || string(env.Data) == "null" {
			return errors.New("应用中心未返回任务数据")
		}
		return json.Unmarshal(env.Data, out)
	}
	return nil
}
func wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
func (c *Center) Upgrade(ctx context.Context, file, target string, record func(string) error) error {
	var start struct {
		ID string `json:"downloadTaskId"`
	}
	if e := c.call(ctx, "download/task", map[string]any{"packageSourceType": "file", "path": file}, &start); e != nil {
		return e
	}
	if start.ID == "" {
		return errors.New("未返回包解析任务 ID")
	}
	stageCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var parsed struct {
		Status    int    `json:"status"`
		App       string `json:"appName"`
		Version   string `json:"version"`
		Type      string `json:"packageType"`
		Installed bool   `json:"installed"`
	}
	for {
		parsed.Status = 0
		if e := c.call(stageCtx, "download/status", map[string]string{"downloadTaskId": start.ID}, &parsed); e != nil {
			return e
		}
		if parsed.Status == 2 {
			break
		}
		if parsed.Status != 1 {
			return fmt.Errorf("更新包解析失败（状态 %d）", parsed.Status)
		}
		if e := wait(stageCtx, c.Interval); e != nil {
			return e
		}
	}
	if parsed.App != App || parsed.Version != target || !parsed.Installed || (parsed.Type != "path" && parsed.Type != "local" && parsed.Type != "file") {
		return errors.New("应用中心解析结果与待升级应用不匹配")
	}
	args := map[string]any{"appName": App, "updateVersion": target, "packageType": parsed.Type, "language": "zh-CN"}
	var info struct {
		Constraint struct {
			Match *bool `json:"isSystemVersionMatch"`
		} `json:"constraint"`
		Wizard struct {
			Volume     int      `json:"installedVolumeID"`
			HasWizard  bool     `json:"hasWizard"`
			HasLicense bool     `json:"hasLicense"`
			Scopes     []string `json:"apiScope"`
		} `json:"wizardInfo"`
		Relation map[string]json.RawMessage `json:"relation"`
	}
	if e := c.call(ctx, "update/info", args, &info); e != nil {
		return e
	}
	if info.Wizard.Volume <= 0 || info.Wizard.HasWizard || info.Wizard.HasLicense || info.Constraint.Match == nil || !*info.Constraint.Match {
		return errors.New("升级需要处理系统约束、许可或向导，请使用飞牛应用中心")
	}
	for _, value := range info.Relation {
		v := string(value)
		if v != "null" && v != "[]" && v != "{}" && v != "false" && v != "0" && v != `""` {
			return errors.New("升级涉及应用依赖变更，请使用飞牛应用中心")
		}
	}
	for _, scope := range info.Wizard.Scopes {
		if scope != "trim.file.sharedAccess" {
			return errors.New("新版本要求额外权限，请使用飞牛应用中心确认")
		}
	}
	args["systemParameters"] = map[string]any{"agreedToProtocol": true, "installVolumeID": info.Wizard.Volume, "dataVolumeId": info.Wizard.Volume, "immediateStart": true}
	args["customParameters"] = []any{}
	// Persist intent before mutation. Transport loss cannot safely be retried.
	if e := record(""); e != nil {
		return e
	}
	var task struct {
		ID string `json:"taskId"`
	}
	if e := c.call(ctx, "update/task", args, &task); e != nil {
		var rejected *rejection
		if errors.As(e, &rejected) {
			return e
		}
		return fmt.Errorf("%w: %v", ErrUncertain, e)
	}
	if task.ID == "" {
		return ErrUncertain
	}
	if e := record(task.ID); e != nil {
		return fmt.Errorf("%w: %v", ErrUncertain, e)
	}
	for {
		var progress struct {
			Status  int    `json:"status"`
			Message string `json:"message"`
		}
		e := c.call(ctx, "common/status", map[string]string{"taskId": task.ID}, &progress)
		if e == nil {
			switch progress.Status {
			case 1:
			case 2, 5:
				v, e := c.Installed()
				if e != nil || v != target {
					return ErrUncertain
				}
				return nil
			default:
				return fmt.Errorf("应用中心升级失败（状态 %d）：%s", progress.Status, progress.Message)
			}
		}
		if e = wait(ctx, c.Interval); e != nil {
			return ErrUncertain
		}
	}
}
func Healthy(ctx context.Context, client *http.Client, target string) error {
	r, _ := http.NewRequestWithContext(ctx, "GET", "http://localhost/app/quarkdrive/api/v1/health", nil)
	r.Header.Set("X-Trim-Isadmin", "true")
	r.Header.Set("X-Trim-Userid", "updater")
	res, e := client.Do(r)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	var h struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
	}
	if res.StatusCode != 200 {
		return errors.New("应用健康接口尚未恢复")
	}
	if e = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&h); e != nil {
		return e
	}
	if !h.OK || h.Version != target {
		return errors.New("运行版本尚未更新")
	}
	return nil
}
