// Testes de policies: pede um NetworkPolicyTest e acompanha o resultado.
import {
  alert, api, button, card, check, datalist, details, dialog, emptyState, field, form, go, h, label, labels, link, menu, notice, onLeave,
  page, resource, search, switcher, table, toolbar,
} from './ui.js';

let tests = [];
let namespaces = [];
let filter = ''; // guardado para quem abre um teste e volta
export const load = async () => {
  const [list, cluster] = await Promise.all([api('GET', 'tests'), api('GET', 'cluster')]);
  tests = list;
  namespaces = cluster.namespaces;
};

const RESULTS = { Pass: ['success', 'Conforme'], Fail: ['danger', 'Divergente'], Inconclusive: ['warning', 'Inconclusivo'] };
const ACCESS = { Allowed: 'Passa', Blocked: 'Bloqueia' };
const REQUESTED_BY = 'netpol.luizfao.github.io/requested-by';
const done = (t) => !!t.status?.completionTime;
const when = (s) => (s ? new Date(s).toLocaleString('pt-BR') : '—');

function summary(t) {
  const s = t.status ?? {};
  if (s.phase === 'Error') return label('danger', 'Não executado');
  if (!done(t)) return label('info', 'Em andamento');
  return labels([['Pass', s.passed], ['Fail', s.failed], ['Inconclusive', s.inconclusive]].filter(([, n]) => n)
    .map(([k, n]) => label(RESULTS[k][0], `${RESULTS[k][1]}: ${n}`)));
}

// poll atualiza a tela enquanto houver um teste em andamento.
function poll(draw) {
  const id = setInterval(async () => {
    if (tests.every(done)) return;
    try { tests = await api('GET', 'tests'); draw(); } catch (e) { clearInterval(id); notice(e.message, true); }
  }, 2000);
  onLeave(() => clearInterval(id));
}

function parseDestinations(text) {
  return text.split(/[\s,]+/).filter(Boolean).map((s) => {
    const m = /^(.+):(\d+)$/.exec(s);
    if (!m) throw new Error(`Destino inválido: "${s}". Use host:porta, como registry.redhat.io:443.`);
    return { host: m[1], port: +m[2] };
  });
}
function parseLabels(text) {
  const pairs = text.split(',').map((s) => s.trim()).filter(Boolean).map((s) => s.split('='));
  if (pairs.some((p) => p.length !== 2 || !p[0])) throw new Error('Labels inválidas. Use chave=valor, separadas por vírgula.');
  return Object.fromEntries(pairs);
}

function create(from) {
  const ns = h('input', { required: true, list: 'test-namespaces', placeholder: 'loja-web', value: from?.metadata.namespace ?? '' });
  const dest = h('input', { placeholder: 'registry.redhat.io:443', value: (from?.spec?.destinations ?? []).map((d) => `${d.host}:${d.port}`).join(', ') });
  const sel = h('input', { placeholder: 'app=loja', value: Object.entries(from?.spec?.podLabels ?? {}).map(([k, v]) => `${k}=${v}`).join(', ') });
  // Sem o painel de efetividade, os namespaces vêm sem logging e o seletor não aparece.
  const found = () => namespaces.find((n) => n.name === ns.value.trim());
  const canMonitor = namespaces.some((n) => n.logging);
  let monitoring = from?.spec?.monitoring;
  const monitor = switcher('Monitorar os bloqueios durante o teste', { onchange: (e) => { monitoring = e.target.checked; } });
  const toggle = monitor.querySelector('input');
  const now = h('div', { class: 'app-subtle' });
  const sync = () => {
    const on = found()?.logging?.enabled;
    toggle.checked = monitoring ?? on ?? false;
    now.textContent = `${on === undefined ? '' : `Agora o monitoramento deste namespace está ${on ? 'ativo' : 'inativo'}. `}Quando o teste termina, ele volta a como estava. Os bloqueios registrados aparecem em Efetividade.`;
  };
  ns.addEventListener('input', () => { monitoring = undefined; sync(); });
  sync();
  dialog('Testar as policies de um namespace', [
    h('p', {}, 'O operador cria pods temporários no namespace, abre conexões de verdade e compara com o que as NetworkPolicies em vigor definem. Leva cerca de um minuto, e os pods são apagados no fim.'),
    datalist('test-namespaces', namespaces.map((n) => n.name)),
    form(field('Namespace', ns), field('Outros destinos', dest, 'Além de DNS, API, rotas, nós e outro namespace. Use host:porta, separados por vírgula.'),
      field('Labels dos pods de teste', sel, 'Deixe em branco, a menos que as policies escolham pods por label. Os pods da aplicação são testados de qualquer forma. Os pods de teste não recebem tráfego da aplicação.'),
      canMonitor && h('div', { class: 'pf-v6-c-form__group' }, monitor, now)),
  ], 'Testar', async () => {
    const spec = { destinations: parseDestinations(dest.value), podLabels: parseLabels(sel.value), ...(canMonitor && { monitoring: toggle.checked }) };
    const t = await api('POST', `namespaces/${encodeURIComponent(ns.value.trim())}/tests`, spec);
    go('tests', t.metadata.namespace, t.metadata.name);
  });
}

export function view(ns, name) {
  if (ns) return viewTest(ns, name);
  const start = button('Testar um namespace', { variant: 'primary', onclick: () => create() });
  const description = 'Conexões reais mostram se o tráfego segue as NetworkPolicies em vigor, criadas ou não por um perfil.';
  if (!tests.length) return page({ title: 'Testes', description }, emptyState('Nenhum teste ainda', 'Escolha um namespace para conferir o que entra e o que sai dele.', start));
  const list = table({
    label: 'Testes',
    columns: [{ title: 'Namespace', sort: (t) => t.metadata.namespace }, { title: 'Início', sort: (t) => t.metadata.creationTimestamp }, 'Pedido por', 'Resultado', { title: '', narrow: true }],
    items: () => tests.filter((t) => t.metadata.namespace.includes(filter)),
    row: (t) => [
      resource('NS', link(t.metadata.namespace, 'tests', t.metadata.namespace, t.metadata.name)),
      when(t.metadata.creationTimestamp), t.metadata.annotations?.[REQUESTED_BY] ?? '—', summary(t),
      menu(`Ações do teste de ${t.metadata.namespace}`, [{ text: 'Repetir', onclick: () => create(t) }, { text: 'Excluir', danger: true, onclick: () => remove(t) }]),
    ],
  });
  poll(() => list.draw());
  return page({ title: 'Testes', description, actions: start }, toolbar(search('Filtrar por namespace', (v) => { filter = v; list.draw(); }, filter)), list);
}

function remove(t) {
  dialog('Excluir este teste?', h('p', {}, `O resultado do teste de ${t.metadata.namespace} será apagado.`), 'Excluir', async () => {
    await api('DELETE', `namespaces/${encodeURIComponent(t.metadata.namespace)}/tests/${encodeURIComponent(t.metadata.name)}`);
    go('tests');
  }, { danger: true });
}

function viewTest(ns, name) {
  const find = () => tests.find((t) => t.metadata.namespace === ns && t.metadata.name === name);
  const breadcrumb = [['Testes', 'tests']];
  if (!find()) return page({ title: name ?? ns, breadcrumb }, emptyState('Não encontrado', 'O teste não existe mais.', link('Voltar para a lista', 'tests')));
  let only = false;
  const tables = [['Egress', 'Saída', 'O que os pods do namespace conseguem alcançar. Controle é a mesma conexão a partir do namespace do operador.'], ['Ingress', 'Entrada', 'Quem consegue alcançar os pods do namespace.']].map(([dir, title, help]) => {
    const checks = () => (find()?.status?.checks ?? []).filter((c) => c.direction === dir && (!only || c.result !== 'Pass'));
    const list = table({
      label: title,
      columns: ['Resultado', { title: 'Conexão', sort: (c) => c.description }, 'Endereço', 'As policies', 'O tráfego', ...(dir === 'Egress' ? ['Controle'] : [])],
      items: checks,
      row: (c) => [
        c.result ? label(...RESULTS[c.result]) : label('info', 'Testando'),
        [c.description, c.message && h('div', { class: 'app-subtle' }, c.message)],
        c.address ? h('code', {}, `${c.address}/${c.protocol}`) : '—',
        [ACCESS[c.expected] ?? '—', c.reason && h('div', { class: 'app-subtle' }, c.reason)],
        ACCESS[c.actual] ?? '—', ...(dir === 'Egress' ? [ACCESS[c.control] ?? '—'] : []),
      ],
      empty: 'Nada a mostrar aqui.',
    });
    return { el: card(title, {}, h('p', { class: 'app-subtle' }, help), list), draw: list.draw };
  });
  const top = h('div', { class: 'app-stack' });
  const draw = () => {
    const t = find();
    if (!t) return;
    const s = t.status ?? {};
    top.replaceChildren(
      ...(s.phase === 'Error' ? [alert('danger', 'O teste não foi executado', s.message)]
        : !done(t) ? [alert('info', 'Teste em andamento', s.message || 'Criando os pods de teste.')]
          : s.failed ? [alert('danger', 'O tráfego não seguiu as policies', s.message)]
            : [alert('success', 'O tráfego seguiu as policies', 'Confira também se o que elas liberam é o que você quer liberar.')]),
      card('Detalhes', {}, details([['Namespace', resource('NS', ns)], ['Pedido por', t.metadata.annotations?.[REQUESTED_BY] ?? '—'],
        ['Início', when(s.startTime)], ['Fim', when(s.completionTime)], ['Resultado', summary(t)],
        ...(t.spec?.monitoring === undefined ? [] : [['Monitoramento durante o teste', t.spec.monitoring ? ['Ativo. ', link('Ver os bloqueios', 'effectiveness', ns)] : 'Inativo']])])));
    for (const x of tables) x.draw();
  };
  draw();
  poll(draw);
  return page({ title: name, breadcrumb, actions: button('Repetir', { onclick: () => create(find()) }) }, top,
    check('Mostrar só o que não está conforme', { onchange: (e) => { only = e.target.checked; draw(); } }), tables.map((x) => x.el));
}
