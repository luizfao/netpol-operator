import { defineConfig } from '@playwright/test';

const url = 'http://127.0.0.1:8099';
export default defineConfig({
  testMatch: '*.spec.js',
  workers: 1, // os testes dividem o mesmo cluster fictício, recriado antes de cada um
  forbidOnly: !!process.env.CI,
  reporter: 'list',
  timeout: 20_000,
  use: {
    baseURL: url, locale: 'pt-BR', viewport: { width: 1366, height: 850 },
    launchOptions: { args: ['--no-proxy-server'] },
  },
  webServer: {
    command: 'go build -o bin/server ./server && exec bin/server 127.0.0.1:8099', url, reuseExistingServer: false, timeout: 300_000,
  },
});
