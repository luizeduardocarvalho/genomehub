import { defineConfig } from 'vitest/config';

// Unit tests run the pure modules (protocol, registry) on Node, which has the
// same WebCrypto Ed25519 as the Workers runtime. The Worker itself is tested
// end to end against `wrangler dev` (test/e2e.sh) with real Go nodes.
export default defineConfig({
  test: { include: ['test/**/*.test.ts'], environment: 'node' },
});
