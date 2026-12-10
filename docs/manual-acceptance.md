# End-to-end acceptance test checklist (test NAS + own authorized Quark account)

Record model, CPU architecture, fnOS version, Quark App version, subscription tier, FPK SHA256, exact failure logs **without cookies/tokens/links**. Never provide third-party login credentials.

## Installation / integration

- [ ] On x86_64 fnOS, official fnpack package installs and launcher icon opens.
- [ ] On ARM64 fnOS, official fnpack package installs and launcher icon opens.
- [ ] Anonymous and non-admin requests to gateway REST endpoints return 403.
- [ ] Admin requests over Unix socket work without opening a TCP management port.
- [ ] Application starts, stops and reports status from fnOS App Center.
- [ ] Upgrade retains account state, settings, tasks and final download files.
- [ ] Data-share path exists, is writable by package user and cannot escape authorized directories.

## QR / personal cloud

- [ ] Open QR screen -> Quark App scans -> confirm -> account nickname displayed.
- [ ] QR expiration and user cancellation display a recoverable error.
- [ ] Relogin after expiration without reinstalling the FPK.
- [ ] Browse root and folders (at least 100 files, pagination), search and download search result.
- [ ] Bulk-select across pages and recursively download a nested folder, preserving hierarchy.
- [ ] Download the same remote file twice; distinct filenames, no overwrite.

## Upload / cloud deletion

- [ ] Upload browser-local files into root and a nested directory; verify bytes/hash by downloading from Quark.
- [ ] Verify multi-file success/failure results, empty files, duplicate names and a file larger than the gateway default body limit.
- [ ] Check a large upload through the actual fnOS gateway for request-size/time limits; close the browser after HTTP 202 and verify the NAS finishes the cloud upload.
- [ ] Verify quota exhaustion, expired login, interrupted connection and insufficient cache space show errors; interrupted reception removes partial cache, failed cloud tasks retain their cache for retry.
- [ ] Pause/retry an upload without reselecting files, restart the service mid-upload, and verify completed/cleared uploads release cache without deleting cloud files.
- [ ] Select cloud files/folders, cancel deletion, and confirm nothing changed; then confirm deletion using disposable test files only.
- [ ] Verify deletion from search results, nested folders, and the application temporary folder; refresh after an uncertain result.

## Shares

- [ ] Resolve share URL without extraction code and with correct extraction code.
- [ ] Wrong extraction code or expired share displays a clear failure.
- [ ] Browse nested share folders and selectively download files.
- [ ] Verify remote temporary saved file ID is retained until local download completes.
- [ ] With cleanup ON, only the application-created saved ID is deleted after success.
- [ ] With cleanup OFF, retained cloud copies remain visible.
- [ ] Quota shortage produces an explicit failure; no user files are deleted.

## Download engine / fault injection

- [ ] Single and multi-part HTTP 206 streams produce byte-for-byte identical SHA256 to origin.
- [ ] Server sending 200 instead of 206 triggers safe sequential fallback.
- [ ] 404/403/429, 5xx, mid-request TCP reset and signed URL expiry are surfaced/retried appropriately.
- [ ] Suspend then resume while chunks are in-flight (including task waiting for semaphore).
- [ ] Kill process mid-chunk; restart preserves completed verified ranges, discards partial chunk.
- [ ] Flip a byte in an already committed .part range; restart detects and re-downloads that range.
- [ ] Simulate crash after final file publish before status persist; restart marks task complete.
- [ ] Simulate disk-full, permission revoked, and disconnected disk: no false COMPLETED.
- [ ] Verify speed, percentage, concurrency and global rate cap on large downloads.

## Release gate

- [ ] `go test -race ./...` passes
- [ ] Official fnpack build runs successfully
- [ ] Both architectures have installation and upgrade evidence
- [ ] No plaintext credentials or share tokens in state file or logs
- [ ] All open blockers are documented in release notes

## v0.1.2 appearance / theme acceptance

1. Set fnOS desktop to dark, launch QuarkDrive, check **我的网盘 / 分享下载 / 下载任务 / 应用设置** all use dark surfaces including the login QR modal (QR canvas remains white).
2. Keep QuarkDrive open and change fnOS dark → light → dark; while **跟随飞牛系统** is selected, verify immediate appearance synchronization without reopening.
3. Choose **浅色模式** in QuarkDrive settings while fnOS is dark; QuarkDrive should remain light during host changes and after reloading the iframe.
4. Switch to **深色模式**, reload and verify persistence. Restore **跟随飞牛系统**.
5. Open QuarkDrive outside the fnOS iframe (in an allowed standalone/test environment), verify browser OS theme fallback and no uncaught cross-origin exceptions.
6. Check modal text, disabled buttons, table header, form placeholders, focus ring, checkbox and navigation contrast in both modes.

Live fnOS theme behavior depends on host version and browser embedding behavior and requires on-device validation.

## 应用内升级（未发布，真机待验证）

- [ ] 首次通过应用中心安装含升级服务的新版；确认 Web/传输 PID 为 quarkdrive，升级守护进程为 root，套接字权限受限。
- [ ] x86_64 与 ARM64 各自检查更新、展示测试版/说明、取消确认、不匹配包/缺少 SHA 禁止安装。
- [ ] 原安装卷升级，停止 Web 后独立 worker 继续执行，账号/授权路径/下载文件及任务不丢失。
- [ ] 页面断线重连，重复点击/重开窗口不创建第二任务；只有安装版本与健康接口均为目标版本才显示成功。
- [ ] 网络断开、应用中心拒绝、任务响应丢失、设备重启与启动失败：显示真实状态，结果不明禁止重复升级。
- [ ] 核对当前 fnOS 的约束/向导/权限字段；有新增授权要求时退回应用中心手动确认。
