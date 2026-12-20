import { defineConfig } from 'vitest/config';
import { cloudflareTest } from '@cloudflare/vitest-plugin';

// Everything runs inside workerd (miniflare). No account, no network.
export default defineConfig({
  plugins: [
    cloudflareTest({
      main: './src/index.ts',
      wrangler: { configPath: './wrangler.test.toml' },
    }),
  ],
  test: {
    include: ['test/**/*.test.ts'],
    // vitest's default is 5 s. Several tests are loops (300 sequential upgrades, 2000-frame floods) and need
    // 5 to 8 s on a loaded machine; they wait on conditions, so a healthy run still ends at once and this is
    // only the failure bound. The flood tests set a longer one of their own (FLOOD_TEST_MS in test/helpers.ts).
    testTimeout: 30_000,
    // expect.poll() defaults to 1 s. Many tests poll for "the server's message reached the Durable Object"
    // (an allow list, a pair window); under load that takes longer than a second. It returns as soon as the
    // condition holds, so this is only the failure bound.
    expect: { poll: { timeout: 10_000 } },
  },
});
