export const DATA_BASE = (import.meta.env.VITE_DATA_BASE ?? '/r2').replace(/\/+$/, '');
export const TRACKER = (import.meta.env.VITE_TRACKER ?? 'https://genomehub-tracker.genomehub-tracker-worker.workers.dev').replace(/\/+$/, '');

export const PUBLIC_MIRROR = 'https://pub-0d606518eb99438ea971b92f0721f593.r2.dev';
export const ORIGIN_KEY = '96ce13dea10cac4446b5ce45222186f76cda7254b45f0f400cf2eb233728764a';

export const REPO_URL = 'https://github.com/luizeduardocarvalho/genomehub';
export const INSTALL_CMD = 'curl -fsSL https://raw.githubusercontent.com/luizeduardocarvalho/genomehub/main/install.sh | sh';
export const INSTALL_CMD_WINDOWS = 'irm https://raw.githubusercontent.com/luizeduardocarvalho/genomehub/main/install.ps1 | iex';

export const APP_VERSION = typeof __APP_VERSION__ === 'string' ? __APP_VERSION__ : 'dev';
