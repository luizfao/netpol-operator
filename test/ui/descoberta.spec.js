import { test, expect, at, accessible } from './base.js';

const time = '2027-01-01T12:00:00Z';
const conn = (id, peer, extra) => ({
  id, direction: 'egress', local: { kind: 'Deployment', namespace: 'loja-web', name: 'site' }, peer, protocol: 'TCP', port: 8080, ips: ['10.128.0.20'],
  flows: 3, firstSeen: time, lastSeen: time, answered: true, class: 'pod', suggested: true, ...extra,
});

test('os acessos repetidos ficam fora da lista e da conta, em um resumo', async ({ page }) => {
  const rows = [
    conn('a', { kind: 'Deployment', namespace: 'loja-web', name: 'catalogo' }),
    conn('b', { name: '10.128.0.21' }, { class: 'unknown', suggested: false, problem: 'IP sem dono', repeats: 'a' }),
  ];
  await page.route('**/api/discovery/loja-web?*', (r) => r.fulfill({ json: {
    rev: '1', lastFlow: time, view: { namespace: 'loja-web', active: false, startedAt: time, startedBy: 'dev', endsAt: time, connections: 2, rows, unmatchedNames: [] },
  } }));
  await page.goto('/#/discovery/loja-web');
  await at(page, 'loja-web');
  const list = page.getByRole('grid', { name: 'Conexões' });
  await expect(list.locator('tbody tr')).toHaveCount(1);
  await expect(list).toContainText('catalogo');
  await expect(list).not.toContainText('10.128.0.21');
  await expect(page.getByText('1 de 1 conexões serão liberadas')).toBeVisible();
  await page.getByText('Ver o acesso repetido').click();
  await expect(page.getByText('site e 10.128.0.21: o mesmo que a saída para catalogo, porta 8080/TCP')).toBeVisible();
  await accessible(page);
});
