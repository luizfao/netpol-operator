// Base dos testes: recria o cluster fictício, falha se a página der erro e confere a acessibilidade.
import { readFile } from 'node:fs/promises';
import { test as base, expect } from '@playwright/test';

const axe = await readFile(new URL('./node_modules/axe-core/axe.min.js', import.meta.url), 'utf8');

export { expect };
export const test = base.extend({
  cluster: ['', { option: true }], // 'novo' é o cluster logo após a instalação
  page: async ({ page, request, cluster }, use) => {
    expect((await request.post(`/test/reset?cluster=${cluster}`)).ok()).toBe(true);
    const errors = [];
    page.on('pageerror', (e) => errors.push(e.message));
    page.on('console', (m) => { if (/Content Security Policy/.test(m.text())) errors.push(m.text()); });
    await use(page);
    expect(errors, 'erros na página').toEqual([]);
  },
});

// visit abre uma tela e espera o título.
export async function visit(page, hash, title) {
  await page.goto(`/#/${hash}`);
  await at(page, title);
}
// O título de um recurso começa com a sigla dele, como NPP.
export const at = (page, title) => expect(heading(page)).toHaveText(new RegExp(`^(NPP|NP|NS)?${title}$`));
export const heading = (page) => page.locator('main').getByRole('heading', { level: 1 });
export const button = (scope, name) => scope.getByRole('button', { name, exact: true });
export const modal = (page) => page.getByRole('dialog');
export const row = (page, name) => page.getByRole('row').filter({ has: page.locator('.app-resource', { hasText: new RegExp(`^(NPP|NP|NS)?${name}$`) }) });

export async function accessible(page) {
  const found = await page.evaluate(`${axe}; axe.run().then((r) => r.violations.map((v) => v.id + ': ' + v.nodes[0].html.slice(0, 200)))`);
  expect(found, 'acessibilidade').toEqual([]);
}
export const rows = (page) => page.locator('tbody tr');
