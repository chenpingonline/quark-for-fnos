# HTTP API v0.1 (development contract)

Production base path: `/app/quarkdrive/api/v1`. Local dev mode base path: `/api/v1`.

A real fnOS administrator must use the platform gateway. For POST, PUT or DELETE, the browser sends `X-QuarkDrive-Request: 1`, Content-Type JSON (except raw file uploads), same-origin credentials.

| Method | Path | Description |
|---|---|---|
| GET | `health` | Version/status |
| GET | `auth/account` | Current Quark account (validates remote session) |
| DELETE | `auth/account` | Logout/delete encrypted credentials |
| POST | `auth/qr-sessions` | New QR login session |
| GET | `auth/qr-sessions/{id}` | Poll QR login state |
| GET | `files?parent=0&page=1` | Personal directory page |
| GET | `files/search?q=...&page=1` | Search personal drive |
| POST | `files/upload?parent=0&name=...` | Raw file body (`application/octet-stream`), known Content-Length, up to 5 GiB. One browser-to-NAS reception at a time. Returns HTTP 202 `{ok,task}` after fsync and durable task creation; cloud transfer runs independently of the request. `kind:"upload"` tasks share task polling/pause/resume/retry. Private cache is retained on pause/failure and removed on completion/record cleanup. Resume/retry restarts the cloud transfer from the cached copy. |
| POST | `files/delete` | JSON `{ "ids": ["fid", ...] }`, 1–100 IDs; deletes cloud files/folders and waits for an upstream task when returned. Returns `{deleted}`; folders include their children. |
| POST | `shares/previews` | JSON `{ "url": "https://pan.quark.cn/s/…", "code": "" }` |
| GET | `shares/previews/{id}/files?parent=0&page=1` | Share tree page |
| POST | `tasks` | Create one or more file/folder download tasks |
| GET | `tasks` | All task status + speed/bytes (tokens redacted) |
| GET | `tasks/{id}` | Task detail |
| POST | `tasks/{id}/pause` | Pause and wait for cancellation |
| POST | `tasks/{id}/resume` | Queue a paused task |
| POST | `tasks/{id}/retry` | Queue a failed task |
| GET/PUT | `settings` | Download configuration (full Settings JSON) |
| GET | `storage/locations` | User-authorized fnOS paths (package-owned application paths excluded) |

Creating tasks:

```json
{
  "source_kind": "personal",
  "parent": "0",
  "preview_id": "",
  "search": "",
  "selected": [{"id":"fid","name":"demo.bin","folder":false,"size":42}],
  "subdir": ""
}
```

For a share task set `source_kind:"share"` and provide a fresh `preview_id` obtained from the preview API. `selected` fields are revalidated against Quark before creating tasks. Folder recursion is server-side. In the current implementation, download location comes from persisted settings; arbitrary location paths cannot be injected through the create task request.

Errors: `{ "error": "..." }` with HTTP status. Task states: `QUEUED`, `RESOLVING`, `DOWNLOADING`, `VERIFYING`, `RETRY_WAIT`, `UPLOADING`, `FAILED`, `PAUSED`, `COMPLETED`. Task progress currently uses a REST polling UI rather than WebSocket.

### 设置运行状态

`GET /api/v1/settings/runtime` 返回 `{ "concurrent": 3 }`，表示当前后台调度并发数。与已保存设置的 `concurrent` 不同时，界面提示重启后台生效；不向 settings PUT 混入运行状态字段。

## 应用更新

以下接口同样要求管理员网关身份；POST 还要求同源与 `X-QuarkDrive-Request: 1`。

| 方法 | `/api/v1/` 路径 | 说明 |
| --- | --- | --- |
| POST | `app/check-update` | 查询固定 GitHub 仓库发布（含测试版），成功结果缓存 60 秒，返回当前/最新版本、说明、可用架构资产和不可升级原因 |
| GET | `app/update-status` | 返回 supported/reason 和持久化 status（stage、target、progress、message、uncertain） |
| POST | `app/update` | 仅接受 `{ "version": "x.y.z" }`，校验更高版本后交给本机升级服务；202 表示受理，不代表安装完成 |

明确拒绝返回 4xx；升级服务连接/响应无法确认时返回 503，前端保持查询并阻止重复提交。开发模式允许检查公开版本，但不允许安装。升级包路径、URL、命令、安装卷均不可由调用方指定。
