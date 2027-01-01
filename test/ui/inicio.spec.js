import { test, expect, at, visit, accessible } from './base.js';

const step = (page) => page.getByRole('listitem').filter({ hasText: 'Próximo' }).filter({ has: page.locator('strong') });

test.describe('logo após a instalação', () => {
  test.use({ cluster: 'novo' });
  test('aponta o primeiro passo que falta', async ({ page }) => {
    await visit(page, '', 'Visão geral');
    await expect(step(page)).toContainText('Escolher os namespaces');
    await expect(page.getByText('0 de 5')).toBeVisible();
    await expect(page.getByText('Nada no momento.')).toBeVisible();
    await accessible(page);
    await step(page).getByRole('link', { name: 'Abrir Namespaces' }).click();
    await at(page, 'Namespaces');
  });
});

test('resume o cluster e mostra o que precisa de atenção', async ({ page }) => {
  await visit(page, '', 'Visão geral');
  await expect(page.getByText('2 de 5')).toBeVisible();
  await expect(page.getByText('100% / 0%')).toBeVisible();
  await expect(step(page)).toContainText('Acompanhar os bloqueios');
  const main = page.locator('main');
  await expect(main.getByText('Conflito: 1')).toBeVisible();
  await expect(main.getByText('Bloqueado: 1')).toBeVisible();
  await expect(main.getByText('1 conexão divergente')).toBeVisible();
  await accessible(page);
  await main.getByRole('link', { name: 'isolamento-loja', exact: true }).click();
  await at(page, 'isolamento-loja');
});

test('continua útil quando parte dos dados não carrega', async ({ page }) => {
  for (const path of ['cluster', 'effectiveness', 'tests', 'discovery']) {
    await page.route(`**/api/${path}`, (r) => r.fulfill({ status: 502, json: { error: 'tempo esgotado' } }));
  }
  await visit(page, '', 'Visão geral');
  await expect(page.getByText('O operador não conseguiu ler os endereços do cluster')).toBeVisible();
  await expect(page.getByText('Conflito: 1')).toBeVisible();
  await expect(page.getByText('Nada no momento.')).toHaveCount(0);
  // O que não deu para conferir não aparece como feito nem como o próximo passo.
  await expect(step(page)).toHaveCount(0);
  await expect(page.getByText('Tudo pronto')).toHaveCount(0);
});

test('mostra o motivo e deixa tentar de novo quando a tela não carrega', async ({ page }) => {
  await page.route('**/api/profiles', (r) => r.fulfill({ status: 502, json: { error: 'tempo esgotado' } }));
  await visit(page, 'profiles', 'Perfis');
  await expect(page.locator('main')).toContainText('tempo esgotado');
  await accessible(page);
  await page.unroute('**/api/profiles');
  await page.getByRole('button', { name: 'Tentar de novo' }).click();
  await expect(page.getByRole('link', { name: 'isolamento-loja' })).toBeVisible();
});

test('quem não administra começa pelas policies que pode ver', async ({ page }) => {
  await page.route('**/api/me', (r) => r.fulfill({ json: { user: 'joao', admin: false, audit: false, version: '9.9.9', policyTests: true, discovery: false, effectiveness: false } }));
  await visit(page, '', 'Policies em uso');
  await expect(page.getByRole('navigation', { name: 'Seções' }).getByRole('link')).toHaveText(['Policies em uso']);
  await page.goto('/#/home');
  await at(page, 'Policies em uso');
});

test('a ajuda mostra a versão e aponta para a documentação dela', async ({ page }) => {
  await visit(page, '', 'Visão geral');
  await page.getByRole('link', { name: 'Ajuda' }).click();
  await at(page, 'Ajuda');
  await expect(page.locator('main')).toContainText('9.9.9');
  const links = page.locator('main a[target=_blank]');
  expect(await links.count()).toBeGreaterThan(5);
  for (const a of await links.all()) await expect(a).toHaveAttribute('rel', 'noopener noreferrer');
  await expect(page.locator('main a[href*="/blob/v9.9.9/docs/uso.md"]').first()).toBeVisible();
  await accessible(page);
});

for (const [name, size, scheme] of [['celular', { width: 390, height: 844 }, 'light'], ['tema escuro', { width: 1366, height: 850 }, 'dark']]) {
  test(`as telas novas cabem e são legíveis: ${name}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme });
    await page.setViewportSize(size);
    for (const [hash, title] of [['', 'Visão geral'], ['profiles/isolamento-loja', 'isolamento-loja'], ['namespaces', 'Namespaces']]) {
      await visit(page, hash, title);
      if (hash === 'namespaces') await page.getByLabel('Selecionar loja-web', { exact: true }).check();
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), `${title} passa da largura da tela`).toBeLessThanOrEqual(0);
      await accessible(page);
    }
  });
}
