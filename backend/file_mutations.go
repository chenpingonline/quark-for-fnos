package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const maxUploadSize int64 = 5 << 30
const ossAgent = "aliyun-sdk-js/6.6.1"

func validDriveID(id string, root bool) bool {
	if id == "" || (!root && id == "0") || len(id) > 256 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func validUploadBucket(bucket string) bool {
	if bucket == "" || len(bucket) > 63 || bucket[0] == '-' || bucket[len(bucket)-1] == '-' {
		return false
	}
	for _, c := range bucket {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

func (s *Server) deleteDriveFiles(w http.ResponseWriter, r *http.Request) {
	var x struct {
		IDs []string `json:"ids"`
	}
	if err := decode(r, &x); err != nil {
		errorReply(w, 400, errors.New("删除参数无效"))
		return
	}
	if len(x.IDs) == 0 || len(x.IDs) > 100 {
		errorReply(w, 400, errors.New("每次请选择 1–100 项"))
		return
	}
	seen := map[string]bool{}
	ids := []string{}
	for _, id := range x.IDs {
		if !validDriveID(id, false) {
			errorReply(w, 400, errors.New("文件 ID 无效，不能删除根目录"))
			return
		}
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	m, err := s.quark.request(r.Context(), "POST", driveBase+"/file/delete", nil, map[string]any{"action_type": 2, "filelist": ids, "exclude_fids": []string{}}, true)
	if err == nil {
		err = s.quark.waitDriveTask(r.Context(), str(dataMap(m)["task_id"]))
	}
	if err != nil {
		errorReply(w, 502, err)
		return
	}
	// A deleted application temp folder must never remain a cached save target.
	_ = s.store.mutate(func(p *Persistent) error {
		for _, id := range ids {
			if id == p.TempFolderID {
				p.TempFolderID = ""
			}
		}
		return nil
	})
	reply(w, 200, map[string]any{"deleted": len(ids)})
}

func (q *Quark) waitDriveTask(ctx context.Context, id string) error {
	if id == "" {
		return nil
	}
	for i := 0; i < 60; i++ {
		m, err := q.request(ctx, "GET", driveBase+"/task", url.Values{"task_id": {id}, "retry_index": {strconv.Itoa(i)}}, nil, true)
		if err != nil {
			return err
		}
		switch num(dataMap(m)["status"]) {
		case 2:
			return nil
		case 3:
			return errors.New("夸克处理任务失败，请刷新网盘确认结果")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return errors.New("夸克处理超时，请刷新网盘确认结果后再操作")
}

// Only the browser-to-NAS reception is tied to this request.
func (s *Server) uploadDriveFile(w http.ResponseWriter, r *http.Request) {
	name, parent := r.URL.Query().Get("name"), r.URL.Query().Get("parent")
	if parent == "" {
		parent = "0"
	}
	if !validDriveID(parent, true) || name == "" || name == "." || name == ".." || len(name) > 255 || strings.ContainsAny(name, "/\\\x00\r\n") {
		errorReply(w, 400, errors.New("文件名或目标目录无效"))
		return
	}
	if r.ContentLength < 0 || r.ContentLength > maxUploadSize {
		errorReply(w, 413, errors.New("单文件最大 5 GiB，且必须提供文件大小"))
		return
	}
	if !s.quark.uploadMu.TryLock() {
		errorReply(w, 409, errors.New("已有文件正在上传，请稍后再试"))
		return
	}
	defer s.quark.uploadMu.Unlock()
	cookie, err := s.store.credential()
	if err != nil || cookie == "" {
		errorReply(w, 401, errors.New("请先扫码登录夸克"))
		return
	}
	free, spaceErr := diskFree(filepath.Dir(s.store.path))
	if spaceErr != nil || free < uint64(r.ContentLength)+(64<<20) {
		errorReply(w, 507, errors.New("应用数据目录空间不足，上传需保留至少 64 MiB 空闲空间"))
		return
	}
	if err := os.MkdirAll(uploadCacheDir(s.store), 0700); err != nil {
		errorReply(w, 500, errors.New("无法创建上传缓存目录"))
		return
	}
	f, err := os.CreateTemp(uploadCacheDir(s.store), ".receiving-*")
	if err != nil {
		errorReply(w, 500, errors.New("无法创建上传缓存，请检查应用数据目录空间和权限"))
		return
	}
	temporary := f.Name()
	defer os.Remove(temporary)
	defer f.Close()
	md, sh := md5.New(), sha1.New() // Quark requires both hashes for instant upload.
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	defer r.Body.Close()
	controller := http.NewResponseController(w)
	timeout := s.uploadIdleTimeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	defer func() { _ = r.Body.Close(); _ = controller.SetReadDeadline(time.Time{}) }()
	n, err := io.Copy(io.MultiWriter(f, md, sh), &idleUploadReader{body: r.Body, controller: controller, timeout: timeout})
	if err != nil || n != r.ContentLength {
		errorReply(w, 400, errors.New("文件接收不完整或缓存空间不足，请重试"))
		return
	}
	if err = f.Sync(); err == nil {
		err = f.Close()
	}
	if err != nil {
		errorReply(w, 500, errors.New("上传缓存保存失败"))
		return
	}
	now := time.Now()
	task := &Task{ID: makeID(), Kind: "upload", Name: name, Relative: name, Destination: r.URL.Query().Get("destination"), UploadParent: parent, Size: n, UploadMD5: hex.EncodeToString(md.Sum(nil)), UploadSHA1: hex.EncodeToString(sh.Sum(nil)), Status: "QUEUED", Created: now, Updated: now}
	// Destination is display-only; the upload target is always UploadParent.
	if len(task.Destination) > 2048 {
		task.Destination = ""
	}
	target, err := uploadCachePath(s.store, task.ID)
	if err == nil {
		err = os.Rename(temporary, target)
	}
	if err != nil {
		errorReply(w, 500, errors.New("上传缓存保存失败"))
		return
	}
	dir, err := os.Open(uploadCacheDir(s.store))
	if err == nil {
		err = dir.Sync()
		_ = dir.Close()
	}
	if err != nil {
		_ = os.Remove(target)
		errorReply(w, 500, errors.New("上传缓存保存失败"))
		return
	}
	s.store.mu.Lock()
	old := s.store.state.Tasks
	s.store.state.Tasks = append(old, task)
	err = s.store.save()
	if err != nil {
		s.store.state.Tasks = old
	}
	s.store.mu.Unlock()
	if err != nil {
		_ = os.Remove(target)
		errorReply(w, 500, errors.New("上传任务保存失败"))
		return
	}
	response := publicTasks([]*Task{task})[0]
	s.engine.launch(task.ID)
	reply(w, 202, map[string]any{"ok": true, "task": response})
}

type ossPart struct {
	Number int    `xml:"PartNumber"`
	ETag   string `xml:"ETag"`
}
type ossComplete struct {
	XMLName xml.Name  `xml:"CompleteMultipartUpload"`
	Parts   []ossPart `xml:"Part"`
}

func (q *Quark) uploadFile(ctx context.Context, f *os.File, name, parent string, size int64, md, sh string, onPart func(int64)) error {
	contentType := mime.TypeByExtension(filepath.Ext(name))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	now := time.Now().UnixMilli()
	m, err := q.request(ctx, "POST", driveBase+"/file/upload/pre", nil, map[string]any{"ccp_hash_update": true, "parallel_upload": true, "pdir_fid": parent, "dir_name": "", "size": size, "file_name": name, "format_type": contentType, "l_updated_at": now, "l_created_at": now}, true)
	if err != nil {
		return err
	}
	d := dataMap(m)
	task := str(d["task_id"])
	if task == "" {
		return errors.New("夸克预上传未返回任务 ID")
	}
	hash, err := q.request(ctx, "POST", driveBase+"/file/update/hash", nil, map[string]any{"task_id": task, "md5": md, "sha1": sh}, true)
	if err != nil {
		return err
	}
	if done, _ := dataMap(hash)["finish"].(bool); done {
		return nil
	}
	bucket, key, uploadID := str(d["bucket"]), str(d["obj_key"]), str(d["upload_id"])
	host := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(str(d["upload_url"]), "https://"), "http://"), "/")
	// Do not send signed authorization or file content to arbitrary destinations.
	if !validUploadBucket(bucket) || key == "" || strings.ContainsAny(key, "?#\r\n") || uploadID == "" || !(host == "pds.quark.cn" || strings.HasSuffix(host, ".pds.quark.cn")) || strings.ContainsAny(host, "/:@?#") {
		return errors.New("夸克返回的上传地址无效")
	}
	endpoint := "https://" + bucket + "." + host + "/" + key
	metadata, _ := m["metadata"].(map[string]any)
	partSize := num(metadata["part_size"])
	if partSize == 0 {
		partSize = 4 << 20
	}
	if partSize < 1<<20 || partSize > 64<<20 || (size+partSize-1)/partSize > 10000 {
		return errors.New("夸克上传分片参数无效")
	}
	parts := ossComplete{}
	for offset, number := int64(0), 1; offset < size || (size == 0 && number == 1); number++ {
		length := min(partSize, size-offset)
		query := fmt.Sprintf("partNumber=%d&uploadId=%s", number, url.QueryEscape(uploadID))
		etag, err := q.ossUploadRequest(ctx, d, "PUT", endpoint, query, contentType, "", "", &uploadReader{ctx: ctx, r: io.NewSectionReader(f, offset, length)}, length)
		if err != nil {
			return err
		}
		if etag == "" {
			return errors.New("夸克上传分片缺少 ETag")
		}
		parts.Parts = append(parts.Parts, ossPart{number, etag})
		offset += length
		if onPart != nil {
			onPart(offset)
		}
		if size == 0 {
			break
		}
	}
	body, err := xml.Marshal(parts)
	if err != nil {
		return err
	}
	digest := md5.Sum(body)
	contentMD5 := base64.StdEncoding.EncodeToString(digest[:])
	callback, err := json.Marshal(d["callback"])
	if err != nil || d["callback"] == nil {
		return errors.New("夸克上传回调参数缺失")
	}
	_, err = q.ossUploadRequest(ctx, d, "POST", endpoint, "uploadId="+url.QueryEscape(uploadID), "application/xml", contentMD5, base64.StdEncoding.EncodeToString(callback), bytes.NewReader(body), int64(len(body)))
	return err
}

func (q *Quark) ossUploadRequest(ctx context.Context, d map[string]any, method, endpoint, query, contentType, md, callback string, body io.Reader, length int64) (string, error) {
	date := time.Now().UTC().Format(http.TimeFormat)
	canonical := method + "\n" + md + "\n" + contentType + "\n" + date + "\n"
	if callback != "" {
		canonical += "x-oss-callback:" + callback + "\n"
	}
	canonical += "x-oss-date:" + date + "\nx-oss-user-agent:" + ossAgent + "\n/" + str(d["bucket"]) + "/" + str(d["obj_key"]) + "?" + query
	auth, err := q.request(ctx, "POST", driveBase+"/file/upload/auth", nil, map[string]any{"task_id": d["task_id"], "auth_info": d["auth_info"], "auth_meta": canonical}, true)
	if err != nil {
		return "", err
	}
	key := str(dataMap(auth)["auth_key"])
	if key == "" {
		return "", errors.New("夸克未返回上传授权")
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint+"?"+query, body)
	if err != nil {
		return "", errors.New("上传请求无效")
	}
	req.ContentLength = length
	if length == 0 {
		req.Body = http.NoBody
	}
	for k, v := range map[string]string{"Authorization": key, "Content-Type": contentType, "Referer": "https://pan.quark.cn/", "x-oss-date": date, "x-oss-user-agent": ossAgent} {
		req.Header.Set(k, v)
	}
	if md != "" {
		req.Header.Set("Content-MD5", md)
	}
	if callback != "" {
		req.Header.Set("x-oss-callback", callback)
	}
	client := &http.Client{Transport: q.client.Transport, Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("上传连接中断或超时，请刷新网盘确认结果")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("夸克上传 HTTP %d，请刷新网盘确认结果", resp.StatusCode)
	}
	if method == "POST" {
		// OSS may report a multipart failure in a 200 XML response.
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return "", errors.New("读取上传确认失败")
		}
		var result map[string]any
		if json.Unmarshal(raw, &result) == nil {
			code, status := str(result["code"]), str(result["status"])
			if (code == "" && status == "") || (code != "" && code != "0" && code != "200" && code != "OK") || (status != "" && status != "0" && status != "200") {
				return "", errors.New("夸克上传回调失败，请刷新网盘确认结果")
			}
		} else {
			var result struct {
				XMLName xml.Name
				ETag    string `xml:"ETag"`
			}
			if xml.Unmarshal(raw, &result) != nil || result.XMLName.Local != "CompleteMultipartUploadResult" || result.ETag == "" {
				return "", errors.New("夸克未返回有效的上传完成确认，请刷新网盘确认结果")
			}
		}
	}
	return strings.Trim(resp.Header.Get("ETag"), "\""), nil
}
