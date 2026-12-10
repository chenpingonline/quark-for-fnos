package main

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func uploadCacheDir(s *Store) string { return filepath.Join(filepath.Dir(s.path), "upload-cache") }
func uploadCachePath(s *Store, id string) (string, error) {
	decoded, err := hex.DecodeString(id)
	if err != nil || len(decoded) != 16 {
		return "", errors.New("上传任务标识无效")
	}
	return filepath.Join(uploadCacheDir(s), id+".bin"), nil
}

type uploadReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *uploadReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(p)
	recordTransfer(r.ctx, int64(n))
	return n, err
}

func (e *Engine) runUpload(ctx context.Context, t *Task, fail func(error)) {
	path, err := uploadCachePath(e.store, t.ID)
	if err != nil {
		fail(err)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		fail(errors.New("上传缓存不可用，请重新选择原文件创建上传任务"))
		return
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() != t.Size {
		fail(errors.New("上传缓存不完整，请重新选择原文件"))
		return
	}
	_ = e.store.setTask(t.ID, func(x *Task) { x.Status = "VERIFYING"; x.Message = ""; x.Speed = 0; x.Downloaded = 0 })
	md, sh := md5.New(), sha1.New()
	// Cache integrity is checked on retry and restart; no browser file handle is needed.
	_, err = io.Copy(io.MultiWriter(md, sh), &uploadHashReader{ctx: ctx, r: f})
	if ctx.Err() != nil {
		return
	}
	if err != nil || hex.EncodeToString(md.Sum(nil)) != t.UploadMD5 || hex.EncodeToString(sh.Sum(nil)) != t.UploadSHA1 {
		fail(errors.New("上传缓存校验失败，请重新选择原文件"))
		return
	}
	if err = e.store.setTask(t.ID, func(x *Task) { x.Status = "UPLOADING" }); err != nil {
		fail(err)
		return
	}
	err = e.quark.uploadFile(ctx, f, t.Name, t.UploadParent, t.Size, t.UploadMD5, t.UploadSHA1, func(n int64) { _ = e.store.setTask(t.ID, func(x *Task) { x.Downloaded = n }) })
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		fail(err)
		return
	}
	if err = e.store.setTask(t.ID, func(x *Task) { x.Status = "COMPLETED"; x.Downloaded = x.Size; x.Speed = 0; x.Message = "" }); err != nil {
		fail(errors.New("上传完成，但任务结果保存失败，请核对网盘后再操作"))
		return
	}
	_ = os.Remove(path)
}

type uploadHashReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *uploadHashReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// Startup only: discard interrupted browser receptions and unreferenced cache files.
func (e *Engine) pruneUploadCache() {
	keep := map[string]bool{}
	for _, t := range e.store.snapshot().Tasks {
		if t.Kind == "upload" && t.Status != "COMPLETED" && t.Status != "CANCELLED" {
			if path, err := uploadCachePath(e.store, t.ID); err == nil {
				keep[filepath.Base(path)] = true
			}
		}
	}
	entries, err := os.ReadDir(uploadCacheDir(e.store))
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || keep[name] {
			continue
		}
		owned := strings.HasPrefix(name, ".receiving-")
		if strings.HasSuffix(name, ".bin") {
			_, err := uploadCachePath(e.store, strings.TrimSuffix(name, ".bin"))
			owned = err == nil
		}
		if owned {
			_ = os.Remove(filepath.Join(uploadCacheDir(e.store), name))
		}
	}
}
