package update

import (
	"archive/tar"
	"compress/gzip"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

func Manifest(b []byte) (map[string]string, error) {
	m := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, errors.New("manifest 格式无效")
		}
		if _, ok = m[k]; ok {
			return nil, errors.New("manifest 字段重复")
		}
		m[k] = strings.TrimSpace(v)
	}
	return m, nil
}
func safeEntry(h *tar.Header, seen map[string]bool) error {
	n := strings.TrimPrefix(h.Name, "./")
	p := path.Clean(n)
	if p == "." && h.Typeflag == tar.TypeDir {
		return nil
	}
	if path.IsAbs(n) || p == ".." || strings.HasPrefix(p, "../") || p != strings.TrimSuffix(n, "/") || seen[p] {
		return errors.New("安装包路径无效或重复")
	}
	seen[p] = true
	if len(seen) > 4096 || h.Size < 0 || h.Size > MaxSize*4 || (h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir) {
		return errors.New("安装包条目不安全")
	}
	return nil
}
func checkPayload(f *os.File, arch string) error {
	if _, e := f.Seek(0, 0); e != nil {
		return e
	}
	gz, e := gzip.NewReader(f)
	if e != nil {
		return e
	}
	defer gz.Close()
	lim := &io.LimitedReader{R: gz, N: MaxSize*4 + 1}
	tr := tar.NewReader(lim)
	seen := map[string]bool{}
	binary := false
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		if e = safeEntry(h, seen); e != nil {
			return e
		}
		if strings.TrimPrefix(h.Name, "./") == "bin/quarkdrive" {
			var b [20]byte
			if _, e = io.ReadFull(tr, b[:]); e != nil {
				return e
			}
			machine := uint16(b[18]) | uint16(b[19])<<8
			want := map[string]uint16{"amd64": 62, "arm64": 183}[arch]
			if string(b[:6]) != "\x7fELF\x02\x01" || machine != want || h.Mode&0111 == 0 {
				return errors.New("安装包程序架构不匹配")
			}
			binary = true
		}
	}
	_, e = io.Copy(io.Discard, lim)
	if e != nil {
		return e
	}
	if lim.N <= 0 || !binary {
		return errors.New("安装包内容超限或缺少程序")
	}
	return nil
}
func Verify(filename, digest, target, arch string) error {
	f, e := os.Open(filename)
	if e != nil {
		return e
	}
	defer f.Close()
	sum := sha256.New()
	n, e := io.Copy(sum, io.LimitReader(f, MaxSize+1))
	if e != nil {
		return e
	}
	if n > MaxSize || "sha256:"+hex.EncodeToString(sum.Sum(nil)) != strings.ToLower(digest) {
		return errors.New("更新包 SHA-256 校验失败")
	}
	if _, e = f.Seek(0, 0); e != nil {
		return e
	}
	gz, e := gzip.NewReader(f)
	if e != nil {
		return e
	}
	defer gz.Close()
	lim := &io.LimitedReader{R: gz, N: MaxSize*4 + 1}
	tr := tar.NewReader(lim)
	seen := map[string]bool{}
	var m map[string]string
	var payloadHash string
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		if e = safeEntry(h, seen); e != nil {
			return e
		}
		switch strings.TrimPrefix(h.Name, "./") {
		case "manifest":
			if h.Size > 65536 || h.Typeflag != tar.TypeReg {
				return errors.New("manifest 无效")
			}
			b, e := io.ReadAll(tr)
			if e != nil {
				return e
			}
			m, e = Manifest(b)
			if e != nil {
				return e
			}
		case "app.tgz":
			if h.Typeflag != tar.TypeReg {
				return errors.New("app.tgz 无效")
			}
			tmp, e := os.CreateTemp(path.Dir(filename), ".payload-")
			if e != nil {
				return e
			}
			func() {
				defer os.Remove(tmp.Name())
				defer tmp.Close()
				sum := md5.New()
				_, e = io.Copy(io.MultiWriter(tmp, sum), tr)
				payloadHash = hex.EncodeToString(sum.Sum(nil))
				if e == nil {
					e = checkPayload(tmp, arch)
				}
			}()
			if e != nil {
				return e
			}
		}
	}
	if _, e = io.Copy(io.Discard, lim); e != nil {
		return e
	}
	v, e := Version(target)
	if e != nil {
		return e
	}
	platform := map[string]string{"amd64": "x86", "arm64": "arm"}[arch]
	if lim.N <= 0 || platform == "" || m["appname"] != App || m["version"] != v || m["platform"] != platform || payloadHash == "" || m["checksum"] != payloadHash {
		return fmt.Errorf("更新包身份、版本、平台或内容校验失败")
	}
	return nil
}
