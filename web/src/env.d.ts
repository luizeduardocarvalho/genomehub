/// <reference types="vite/client" />

declare const __APP_VERSION__: string;

interface ImportMetaEnv {
  /** Base URL of the static catalog (registry.json, genomes/*). Default: the same-origin /r2 proxy. */
  readonly VITE_DATA_BASE?: string;
  /** Tracker base URL for the live network view. */
  readonly VITE_TRACKER?: string;
}

declare module 'virtual:genomehub-docs' {
  /** The guides in docs/guides, rendered at build time (src/docs/render.ts Guide[]), in reading order. */
  export const guides: unknown[];
}
