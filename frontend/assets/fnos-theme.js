import { getHost } from './fnos-host.js';

// Official bridge is bundled locally; no CDN or parent-window probing.
try {
  await window.QuarkDriveTheme.connectHost(getHost());
} catch (_) {
  window.QuarkDriveTheme.apply();
}
