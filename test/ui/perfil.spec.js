import { test, expect, at, visit, heading, button, modal, row, rows, accessible } from './base.js';

const table = (page) => page.locator('table');

test('a página do perfil mostra a situação e o motivo em cada namespace', async ({ page }) => {
  await visit(page, 'profiles/isolamento-loja', 'isolamento-loja');
  await expect(page.getByText('2 namespaces estão sem as policies deste perfil')).toBeVisible();
  // O que precisa de ação vem primeiro.
  await expect(rows(page).first()).toContainText('loja-web');
  await expect(row(page, 'loja-web')).toContainText('já existe a NetworkPolicy "entrada"');
  await expect(row(page, 'loja-web')).toContainText('Apague ou renomeie a policy');
  await expect(row(page, 'openshift-ingress')).toContainText('namespace de sistema');
  await expect(row(page, 'loja-nova')).toContainText('Não existe');
  await expect(page.getByText('2 de 4')).toBeVisible();
  await accessible(page);

  await page.getByLabel('Situação', { exact: true }).selectOption('Aplicado');
  await expect(rows(page)).toHaveCount(2);
  await page.getByLabel('Filtrar por nome').fill('fila');
  await expect(rows(page)).toHaveCount(1);
  await page.getByLabel('Filtrar por nome').fill('nada');
  await expect(table(page)).toContainText('Nenhum namespace com estes filtros.');
});

test('a situação se atualiza sozinha, sem tirar o foco nem o filtro', async ({ page }) => {
  await page.clock.install();
  await visit(page, 'profiles/isolamento-loja', 'isolamento-loja');
  await page.getByLabel('Filtrar por nome').fill('loja-web');
  const link = row(page, 'loja-web').getByRole('link');
  await link.focus();
  await page.route('**/api/profiles', async (r) => {
    const json = await (await r.fetch()).json();
    const p = json.find((x) => x.metadata.name === 'isolamento-loja');
    p.metadata.resourceVersion = '1000';
    Object.assign(p.status.namespaces.find((n) => n.name === 'loja-web'), { state: 'Applied', message: undefined });
    await r.fulfill({ json });
  });
  await page.clock.runFor(6000);
  await expect(row(page, 'loja-web')).toContainText('Aplicado');
  await expect(link).toBeFocused();
  await expect(rows(page)).toHaveCount(1);
  await expect(page.getByText('1 namespace está sem as policies deste perfil')).toBeVisible();
});

test('mostra o YAML e as policies deste cluster', async ({ page }) => {
  await visit(page, 'profiles/isolamento-padrao', 'isolamento-padrao');
  await expect(page.getByText('Este perfil ainda não vale para nenhum namespace')).toBeVisible();
  await expect(page.locator('main')).toContainText('kind: NetworkPolicyProfile');
  await page.getByRole('tab', { name: 'Policies neste cluster' }).click();
  await expect(page.locator('main')).toContainText('192.0.2.0/24'); // calculado com os IPs do cluster
  await expect(page.getByRole('tab', { name: 'Policies neste cluster' })).toBeFocused();
  await accessible(page);
});

test('um perfil que não existe mais leva de volta à lista', async ({ page }) => {
  await visit(page, 'profiles/nenhum', 'nenhum');
  await expect(page.locator('main')).toContainText('Não encontrado');
});

test('o filtro e a posição da lista continuam depois de abrir um perfil e voltar', async ({ page }) => {
  await visit(page, 'profiles', 'Perfis');
  await page.getByLabel('Filtrar por nome').fill('loja');
  await expect(rows(page)).toHaveCount(1);
  await page.getByRole('link', { name: 'isolamento-loja' }).click();
  await at(page, 'isolamento-loja');
  await expect(heading(page)).toBeFocused();
  await page.goBack();
  await at(page, 'Perfis');
  await expect(page.getByLabel('Filtrar por nome')).toHaveValue('loja');
  await expect(rows(page)).toHaveCount(1);

  await page.setViewportSize({ width: 1366, height: 400 });
  await visit(page, 'policies', 'Policies em uso');
  await page.getByLabel('Filtrar').fill('loja');
  const main = page.locator('main');
  await main.evaluate((e) => { e.scrollTop = 60; });
  const y = await main.evaluate((e) => e.scrollTop);
  expect(y).toBeGreaterThan(0);
  await rows(page).last().getByRole('link').first().click();
  await at(page, 'entrada');
  await page.goBack();
  await at(page, 'Policies em uso');
  await expect(page.getByLabel('Filtrar')).toHaveValue('loja');
  expect(await main.evaluate((e) => e.scrollTop)).toBe(y);
});

test('remover uma regra deixa o foco na seguinte', async ({ page }) => {
  await visit(page, 'profiles/isolamento-padrao/edit', 'Editar isolamento-padrao');
  await button(page, 'Remover Router do OpenShift').focus();
  await page.keyboard.press('Enter');
  await expect(button(page, 'Remover Router do OpenShift')).toHaveCount(0);
  await expect(button(page, 'Remover Componentes em host network')).toBeFocused();
  await accessible(page);
});

test('a janela devolve o foco ao botão que a abriu', async ({ page }) => {
  await visit(page, 'profiles/isolamento-padrao/edit', 'Editar isolamento-padrao');
  await button(page, 'Editar YAML').click();
  await expect(modal(page)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(modal(page)).toBeHidden();
  await expect(button(page, 'Editar YAML')).toBeFocused();
});

test('confirma antes de aplicar e volta para a página do perfil', async ({ page }) => {
  await visit(page, 'profiles/isolamento-loja/edit', 'Editar isolamento-loja');
  await page.getByLabel('Descrição').fill('Nova descrição');
  await button(page, 'Remover Router do OpenShift').click();
  await button(page, 'Salvar').click();
  await expect(modal(page)).toContainText('terão as policies atualizadas');
  let [p] = await (await page.request.get('/api/profiles')).json();
  expect(p.spec.description, 'nada é gravado antes do sim').not.toBe('Nova descrição');
  await button(modal(page), 'Salvar e aplicar').click();
  await at(page, 'isolamento-loja');
  await expect(page.locator('main')).toContainText('Nova descrição');
  [p] = await (await page.request.get('/api/profiles')).json();
  expect(p.spec.policies[0].spec.ingress).toHaveLength(1);
});

test('sair do editor com alterações pede confirmação', async ({ page }) => {
  await visit(page, 'profiles', 'Perfis');
  await visit(page, 'profiles/isolamento-loja/edit', 'Editar isolamento-loja');
  await page.getByLabel('Descrição').fill('Outra');
  await button(page, 'Cancelar').click();
  await expect(modal(page)).toContainText('Sair sem salvar?');
  await accessible(page);
  await button(modal(page), 'Continuar editando').click();
  await expect(page.getByLabel('Descrição')).toHaveValue('Outra');
  await button(page, 'Cancelar').click();
  await button(modal(page), 'Sair sem salvar').click();
  await at(page, 'isolamento-loja');
});

test('voltar pelo navegador com alterações também pede confirmação', async ({ page }) => {
  await visit(page, 'profiles', 'Perfis');
  await visit(page, 'profiles/isolamento-loja/edit', 'Editar isolamento-loja');
  await page.getByLabel('Descrição').fill('Outra');
  await page.goBack();
  await button(modal(page), 'Sair sem salvar').click();
  await at(page, 'Perfis');
});

test('cria um perfil em simulação, sem pedir confirmação', async ({ page }) => {
  await visit(page, 'profiles', 'Perfis');
  await button(page, 'Criar perfil').click();
  await at(page, 'Criar perfil');
  await page.getByLabel('Nome', { exact: true }).or(page.getByLabel(/^Nome\s*\*/)).first().fill('novo');
  await button(page, 'Criar').click();
  await at(page, 'novo');
  await expect(page.locator('main')).toContainText('Simulação');
});

test('excluir mostra os namespaces que perdem as policies', async ({ page }) => {
  await visit(page, 'profiles/isolamento-loja', 'isolamento-loja');
  await button(page, 'Ações de isolamento-loja').click();
  await page.getByText('Excluir perfil').click();
  await expect(modal(page)).toContainText('2 namespaces deixam de ter as policies deste perfil');
  await button(modal(page), 'Excluir').click();
  await at(page, 'Perfis');
  await expect(page.getByRole('link', { name: 'isolamento-loja' })).toHaveCount(0);
});

test('o aviso de sair sem salvar aparece mesmo sem nada em foco', async ({ page }) => {
  await visit(page, 'profiles', 'Perfis');
  await page.goto('/#/profiles/isolamento-loja/edit');
  await page.getByLabel('Descrição').fill('Outra');
  await page.evaluate(() => document.activeElement.blur());
  await page.goBack();
  await expect(modal(page)).toContainText('Sair sem salvar?');
});
