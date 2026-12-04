/// <reference types="vite/client" />

declare const __APP_VERSION__: string;

interface ImportMetaEnv {
  readonly VITE_DATA_BASE?: string;
  readonly VITE_TRACKER?: string;
}

declare module 'virtual:genomehub-docs' {
  export const guides: unknown[];
}
