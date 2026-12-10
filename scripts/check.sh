#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# Match the audited compiler even when a newer/older global Go is installed.
export GOTOOLCHAIN="go$(awk '$1 == "go" {print $2}' "$ROOT/backend/go.mod")"
(cd "$ROOT/backend" && go test -race ./... && go vet ./...)
node --check "$ROOT/frontend/assets/app.js"
node --check "$ROOT/frontend/assets/app-updates.js"
node --input-type=module --check < "$ROOT/frontend/assets/fnos-theme.js"
node --input-type=module --check < "$ROOT/frontend/assets/fnos-host.js"
node --input-type=module --check < "$ROOT/frontend/vendor/trim-web-app.js"
node --check "$ROOT/frontend/assets/file-pages.js"
node --check "$ROOT/frontend/assets/qr.js"
node --test "$ROOT/tests/theme.test.cjs" "$ROOT/tests/file-pages.test.cjs" "$ROOT/tests/logout.test.cjs" "$ROOT/tests/membership-view.test.cjs" "$ROOT/tests/upload-tasks.test.cjs" "$ROOT/tests/authorization.test.cjs" "$ROOT/tests/app-updates.test.cjs"
for script in "$ROOT"/packaging/fnos/cmd/*; do sh -n "$script"; done
for script in "$ROOT"/scripts/*.sh; do bash -n "$script"; done
python3 "$ROOT/scripts/audit-fpk.py" --source
python3 "$ROOT/tests/packaging_test.py"
bash -n "$ROOT/tests/fnos-lifecycle.sh"

bash -n "$ROOT/tests/fnos-root-lifecycle.sh"
