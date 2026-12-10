# Security model and known risks

- Production uses a Unix domain socket under the fnOS target directory. Requests must enter through fnOS gateway, which supplies `X-Trim-Isadmin` and `X-Trim-Userid`. If any untrusted process can directly connect to the Unix socket, it can forge these headers; check permissions on real fnOS.
- `QUARKDRIVE_DEV=1` disables the gateway check and listens on localhost. Do not expose dev mode.
- Mutation APIs require `X-QuarkDrive-Request: 1`; explicit cross-site and same-site Fetch Metadata are rejected. When the production gateway rewrites Host and Fetch Metadata is absent, requests with an HTTP(S) Origin require the administrator-bound page token issued in the uncached application HTML. This is a defense-in-depth measure, not a replacement for gateway authentication and deployment controls.
- Local auth credentials and share access tokens are encrypted with AES-256-GCM using a key file next to persisted state (permissions 0600). System administrator access to the NAS can reveal both key and data.
- All returned task JSON strips share tokens. The QR session QR URL is delivered only to the authenticated session UI. Do not put credentials or signed download URLs in logs.
- Download URL validation allows HTTPS/443 and public IP destinations. Redirects are restricted and the transport revalidates DNS at socket connect to reduce SSRF/DNS-rebinding risk.
- Download reads, cache creation and no-clobber publication use held directory descriptors and no-follow opens. Cache directories must be application-owned and private; partial files must be application-owned regular files with one link. Parent path replacement cannot redirect later operations through a symlink. A privileged user can still move an already-open directory or modify application-owned state; this is not a defense against root or the application UID.
- Tasks are bound to the destination at creation. Ensure each destination remains an authorized fnOS path if permissions change; full dynamic ACL revocation monitoring is not implemented.
- Browser uploads have a 60-second idle read deadline, refreshed per body read, so slow/stalled connections release the reception slot without imposing a short total transfer deadline. Gateway limits must still be validated on fnOS.
- Build and check scripts select Go 1.26.10 from `backend/go.mod`; existing binaries require rebuilding to receive standard-library fixes.
- Downloads are staged in `.quarkdrive-part`. Completed ranges are SHA256 checked at restart; full file is locally hashed. Without an independent cloud-provided checksum, local SHA does not prove equivalence to the remote original.
- Completed file is created using no-clobber hard link (requires a filesystem supporting hard links). Crash after publish can be reconciled using the saved SHA256.
- Deleting a share saved file uses the recorded ID created by the app; remote task directories can remain if cleanup fails.
- Account or share sessions depend on undocumented third-party interfaces which can change. Do not attempt to evade service restrictions.

## In-app updater (unreleased)

The root lifecycle starts a dedicated updater and uses `runuser` for the Web/download process, which also refuses production root execution. The updater executable and every resolved parent must be root-owned and not group/world writable. The gateway socket remains `app.sock`, linked to the package account's private persistent directory.

The updater accepts only a target version through a root-owned `0660` Unix socket accessible to the package group. Its state and copied worker live in root-only `/var/lib/quarkdrive-updater`. The worker runs in a separate systemd unit so application stop/upgrade does not terminate it. A file lock plus persisted mutation intent prevents duplicate installs after an ambiguous response. No shell, custom URL, file path or installation volume is accepted from the browser.

Updates trust the fixed `chenpingonline/quark-for-fnos` GitHub release publisher and GitHub HTTPS/SHA-256 metadata; this is not an independent signature or protection against repository compromise. Downloads have size/time limits and restricted redirects. Package identity, numeric version, exact native platform, payload checksum and ELF architecture are checked without extraction or execution. Drafts are excluded; numeric prereleases are visibly labeled. Missing digests disable automatic installation. The center's parsed identity/type, existing volume, constraints, license, wizard and additional API scopes are checked before mutation. Success requires both installed and running target versions.

The fnOS application-center Unix RPC is a compatibility boundary and may vary across OS releases. Real-device root ownership, socket access, in-place upgrade, data retention and recovery remain required acceptance checks. An interrupted ambiguous install intentionally requires application-center inspection instead of automatically retrying.
