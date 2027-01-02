import { test, expect, visit, button, modal, rows, accessible } from './base.js';

const selection = (page) => page.getByRole('region', { name: 'Namespaces selecionados' });
const all = (page) => page.getByLabel(/^Selecionar os? .*da lista$/);
const filter = (page) => page.getByLabel('Filtrar por nome');
const pick = (page, name) => page.getByLabel(`Selecionar ${name}`, { exact: true });

test.beforeEach(({ page }) => visit(page, 'namespaces', 'Namespaces'));

test('separa aplicações e plataforma', async ({ page }) => {
  const type = page.getByLabel('Tipo de namespace');
  await expect(rows(page)).toHaveCount(5);
  await type.selectOption('Plataforma');
  await expect(rows(page)).toHaveCount(6);
  await expect(page.locator('tbody')).not.toContainText('loja-');
  await type.selectOption('Todos');
  await expect(rows(page)).toHaveCount(11);
  await type.selectOption('Aplicações');
  await filter(page).fill('openshift');
  await expect(page.locator('tbody')).toContainText('Mude o tipo para Todos');
  await expect(all(page)).toBeDisabled();
});

test('selecionar os da lista vale só para o que o filtro mostra', async ({ page }) => {
  await filter(page).fill('loja-');
  await expect(rows(page)).toHaveCount(3);
  await all(page).check();
  await expect(selection(page).getByRole('listitem')).toHaveText(['loja-banco', 'loja-fila', 'loja-web']);
  await pick(page, 'loja-fila').uncheck();
  expect(await all(page).evaluate((e) => e.indeterminate)).toBe(true);
  await filter(page).fill('');
  await expect(selection(page)).toContainText('2 selecionados');
  await expect(pick(page, 'financeiro')).not.toBeChecked();
  await accessible(page);
});

test('o selecionado que o filtro esconde continua contando, e dá para retirá-lo', async ({ page }) => {
  await pick(page, 'financeiro').check();
  await pick(page, 'rh-portal').check();
  await expect(selection(page)).not.toContainText('não aparece');
  await filter(page).fill('rh');
  await expect(selection(page)).toContainText('1 deles não aparece com este filtro');
  // Limpar as linhas do filtro não mexe no que está escondido.
  await all(page).uncheck();
  await expect(selection(page).getByRole('listitem')).toHaveText(['financeiro']);
  await button(selection(page), 'Retirar financeiro da seleção').click();
  await expect(selection(page)).toBeHidden();
  await expect(all(page)).toBeFocused();
  await filter(page).fill('');
  await expect(pick(page, 'financeiro')).not.toBeChecked();
});

test('aplicar vale para todos os selecionados, mesmo os escondidos', async ({ page }) => {
  await pick(page, 'financeiro').check();
  await pick(page, 'rh-portal').check();
  await filter(page).fill('rh');
  await page.getByLabel('Perfil', { exact: true }).selectOption('isolamento-loja');
  await button(page, 'Aplicar perfil').click();
  // Os dois e a loja-web, que ainda está sem as policies.
  await expect(modal(page)).toContainText('3 namespaces passam a ter as policies deste perfil');
  await expect(modal(page)).toContainText('financeiro');
  await accessible(page);
  await button(modal(page), 'Cancelar').click();
  await expect(button(page, 'Aplicar perfil')).toBeFocused();
  await expect(selection(page)).toContainText('2 selecionados');
  await button(page, 'Aplicar perfil').click();
  await button(modal(page), 'Aplicar').click();
  await expect(page.locator('#notice')).toContainText('aplicado em 2 namespaces');
  await expect(selection(page)).toBeHidden();
  const [p] = await (await page.request.get('/api/profiles')).json();
  expect(p.spec.namespaces).toEqual(['loja-*', 'loja-nova', 'openshift-ingress', 'financeiro', 'rh-portal']);
});

test('avisa antes de atuar em um namespace de sistema', async ({ page }) => {
  await page.getByLabel('Tipo de namespace').selectOption('Plataforma');
  await pick(page, 'openshift-dns').check();
  await page.getByLabel('Perfil', { exact: true }).selectOption('isolamento-loja');
  await button(page, 'Aplicar perfil').click();
  await expect(modal(page)).toContainText('Há namespaces de sistema nesta lista');
});

test('esquece o selecionado que foi excluído do cluster', async ({ page }) => {
  await pick(page, 'financeiro').check();
  await pick(page, 'rh-portal').check();
  await page.route('**/api/cluster', async (r) => {
    const json = await (await r.fetch()).json();
    json.namespaces = json.namespaces.filter((n) => n.name !== 'financeiro');
    await r.fulfill({ json });
  });
  await visit(page, 'profiles', 'Perfis');
  await visit(page, 'namespaces', 'Namespaces');
  await expect(selection(page).getByRole('listitem')).toHaveText(['rh-portal']);
});

test('o perfil e os botões ficam abaixo dos filtros', async ({ page }) => {
  const top = async (l) => (await l.boundingBox()).y;
  const filters = await top(filter(page));
  for (const l of [page.getByLabel('Perfil', { exact: true }), button(page, 'Aplicar perfil'), button(page, 'Retirar perfil')]) {
    expect(await top(l)).toBeGreaterThan(filters + 20);
  }
  expect(Math.abs(await top(page.getByLabel('Tipo de namespace')) - filters)).toBeLessThan(10);
});
