/**
 * Network endpoints. Catalog files are read through the same-origin /r2 proxy
 * (netlify.toml) because the public r2.dev bucket URL sends no CORS headers.
 * Once a custom domain with CORS fronts the bucket (docs/custom-domain.md),
 * set VITE_DATA_BASE to it and drop the proxy.
 */
export const DATA_BASE = (import.meta.env.VITE_DATA_BASE ?? '/r2').replace(/\/+$/, '');
export const TRACKER = (import.meta.env.VITE_TRACKER ?? 'https://genomehub.duckdns.org:9000').replace(/\/+$/, '');

/** The public mirror and its signing key: the CLI's built-in defaults (cmd/config.go). */
export const PUBLIC_MIRROR = 'https://pub-0d606518eb99438ea971b92f0721f593.r2.dev';
export const ORIGIN_KEY = 'f6208cf8aceecaab4bda26f254e714f646e22b5a3209070f08701f756df31d29';

export const REPO_URL = 'https://github.com/luizeduardocarvalho/genomehub';
export const INSTALL_CMD = 'curl -fsSL https://raw.githubusercontent.com/luizeduardocarvalho/genomehub/main/install.sh | sh';

export const APP_VERSION = typeof __APP_VERSION__ === 'string' ? __APP_VERSION__ : 'dev';
