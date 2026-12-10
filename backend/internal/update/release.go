// Package update implements QuarkDrive's fixed-source, verified fnOS updater.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const Repository = "chenpingonline/quark-for-fnos"
const App = "quarkdrive"
const MaxSize int64 = 64 << 20

var versionRE = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func Version(s string) (string, error) {
	if !versionRE.MatchString(s) {
		return "", errors.New("版本号无效")
	}
	s = strings.TrimPrefix(s, "v")
	for _, n := range strings.Split(s, ".") {
		if _, err := strconv.ParseUint(n, 10, 32); err != nil {
			return "", err
		}
	}
	return s, nil
}
func Newer(a, b string) bool {
	a, e := Version(a)
	if e != nil {
		return false
	}
	b, e = Version(b)
	if e != nil {
		return false
	}
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range x {
		u, _ := strconv.ParseUint(x[i], 10, 32)
		v, _ := strconv.ParseUint(y[i], 10, 32)
		if u != v {
			return u > v
		}
	}
	return false
}
func Trusted(raw string) bool {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" {
		return false
	}
	return u.Host == "api.github.com" || u.Host == "github.com" || u.Host == "release-assets.githubusercontent.com" || u.Host == "objects.githubusercontent.com"
}
func Client() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.ResponseHeaderTimeout = 20 * time.Second
	return &http.Client{Transport: t, Timeout: 15 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 4 || !Trusted(r.URL.String()) {
			return errors.New("拒绝不受信任的更新重定向")
		}
		return nil
	}}
}

type Asset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}
type Release struct {
	Tag     string  `json:"tag_name"`
	Draft   bool    `json:"draft"`
	Preview bool    `json:"prerelease"`
	Notes   string  `json:"body"`
	Assets  []Asset `json:"assets"`
}
type Info struct {
	Current   string `json:"current"`
	Latest    string `json:"latest,omitempty"`
	Available bool   `json:"available"`
	Preview   bool   `json:"preview"`
	Notes     string `json:"notes,omitempty"`
	URL       string `json:"url,omitempty"`
	Asset     *Asset `json:"asset,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

func getJSON(ctx context.Context, c *http.Client, path string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/"+Repository+path, nil)
	r.Header.Set("Accept", "application/vnd.github+json")
	r.Header.Set("User-Agent", "QuarkDrive-updater")
	res, e := c.Do(r)
	if e != nil {
		return errors.New("无法连接 GitHub，请检查 NAS 网络后重试")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("检查发布版本失败（HTTP %d）", res.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, 2<<20+1))
	if e != nil || len(b) > 2<<20 {
		return errors.New("发布信息过大或不完整")
	}
	return json.Unmarshal(b, out)
}
func Select(r Release, arch string) (Asset, error) {
	v, e := Version(r.Tag)
	if e != nil || r.Draft || r.Tag != "v"+v {
		return Asset{}, errors.New("发布版本无效")
	}
	label := map[string]string{"amd64": "x86_64", "arm64": "arm64"}[arch]
	if label == "" {
		return Asset{}, errors.New("当前架构不支持应用内升级")
	}
	for _, a := range r.Assets {
		if a.Name != "QuarkDrive_"+v+"_"+label+".fpk" {
			continue
		}
		u, e := url.Parse(a.URL)
		if e != nil || !Trusted(a.URL) || u.Host != "github.com" || u.Path != "/"+Repository+"/releases/download/"+r.Tag+"/"+a.Name || u.RawQuery != "" || a.Size <= 0 || a.Size > MaxSize {
			return Asset{}, errors.New("发布安装包信息无效")
		}
		if !regexp.MustCompile(`^sha256:[0-9a-fA-F]{64}$`).MatchString(a.Digest) {
			return Asset{}, errors.New("发布安装包缺少 SHA-256 校验，暂不能一键升级")
		}
		return a, nil
	}
	return Asset{}, errors.New("该版本尚未提供当前架构的安装包")
}

// This experimental application publishes pre-releases too. They are labelled
// explicitly; drafts and arbitrary suffix versions are never considered.
func Check(ctx context.Context, c *http.Client, current, arch string) (Info, error) {
	out := Info{Current: current}
	var releases []Release
	if e := getJSON(ctx, c, "/releases?per_page=100", &releases); e != nil {
		return out, e
	}
	var best *Release
	for i := range releases {
		r := &releases[i]
		if v, e := Version(r.Tag); e != nil || r.Draft || r.Tag != "v"+v {
			continue
		}
		if best == nil || Newer(r.Tag, best.Tag) {
			best = r
		}
	}
	if best == nil {
		out.Reason = "仓库尚无可用发布版本"
		return out, nil
	}
	out.Latest, _ = Version(best.Tag)
	out.Available = Newer(out.Latest, current)
	out.Preview = best.Preview
	out.Notes = best.Notes
	out.URL = "https://github.com/" + Repository + "/releases/tag/" + best.Tag
	if _, e := Version(current); e != nil {
		out.Reason = "开发预览版本不能直接升级"
		return out, nil
	}
	if a, e := Select(*best, arch); e != nil {
		out.Reason = e.Error()
	} else {
		out.Asset = &a
	}
	return out, nil
}
func Resolve(ctx context.Context, c *http.Client, target, arch string) (Asset, error) {
	v, e := Version(target)
	if e != nil {
		return Asset{}, e
	}
	var r Release
	if e = getJSON(ctx, c, "/releases/tags/v"+v, &r); e != nil {
		return Asset{}, e
	}
	if r.Tag != "v"+v {
		return Asset{}, errors.New("发布版本不匹配")
	}
	return Select(r, arch)
}
