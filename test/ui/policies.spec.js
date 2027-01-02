import { test, expect, at, visit, rows, accessible } from './base.js';

test('separa as policies das aplicações e da plataforma, e lembra a escolha', async ({ page }) => {
  await visit(page, 'policies', 'Policies em uso');
  const type = page.getByLabel('Tipo de namespace');
  await expect(rows(page)).toHaveCount(3);
  await expect(page.locator('tbody')).not.toContainText('openshift-dns');
  await accessible(page);
  await type.selectOption('Todos');
  await expect(rows(page)).toHaveCount(4);
  await type.selectOption('Plataforma');
  await expect(rows(page)).toHaveCount(1);
  await page.getByRole('link', { name: 'plataforma', exact: true }).click();
  await at(page, 'plataforma');
  await page.goBack();
  await at(page, 'Policies em uso');
  await expect(type).toHaveValue('system');
  await expect(rows(page)).toHaveCount(1);
  await page.getByLabel('Filtrar por namespace ou nome').fill('loja');
  await expect(page.locator('tbody')).toContainText('Mude o tipo para Todos');
});
