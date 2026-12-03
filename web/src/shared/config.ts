/**
 * Network endpoints. Catalog files are read through the same-origin /r2 proxy
 * (netlify.toml) because the public r2.dev bucket URL sends no CORS headers.
 * Once a custom domain with CORS fronts the bucket (docs/custom-domain.md),
 * set VITE_DATA_BASE to it and drop the proxy.
 */
export const DATA_BASE = (import.meta.env.VITE_DATA_BASE ?? '/r2').replace(/\/+$/, '');
export const TRACKER = (import.meta.env.VITE_TRACKER ?? 'https://genomehub-tracker.genomehub-tracker-worker.workers.dev').replace(/\/+$/, '');

/** The public mirror and its signing key: the CLI's built-in defaults (cmd/config.go). */
export const PUBLIC_MIRROR = 'https://pub-0d606518eb99438ea971b92f0721f593.r2.dev';
export const ORIGIN_KEY = '96ce13dea10cac4446b5ce45222186f76cda7254b45f0f400cf2eb233728764a';

export const REPO_URL = 'https://github.com/luizeduardocarvalho/genomehub';
export const INSTALL_CMD = 'curl -fsSL https://raw.githubusercontent.com/luizeduardocarvalho/genomehub/main/install.sh | sh';

export const APP_VERSION = typeof __APP_VERSION__ === 'string' ? __APP_VERSION__ : 'dev';
