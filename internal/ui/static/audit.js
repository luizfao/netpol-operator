// Auditoria: lista filtrada no servidor, detalhe com o que mudou e exportação.
import { alert, api, button, card, control, details, emptyState, go, h, label, link, menu, page, resource, run, search, table, toolbar } from './ui.js';

const SOURCES = { interface: 'Interface', operador: 'Operador', api: 'oc, console ou GitOps', observado: 'Sem autoria conhecida', sistema: 'Auditoria' };
const RESULTS = { success: ['success', 'Concluída'], denied: ['danger', 'Recusada'], error: ['warning', 'Falhou'] };
const ACTIONS = {
  create: 'Criou', update: 'Alterou', delete: 'Apagou', request: 'Tentou', 'audit.start': 'Iniciou a auditoria',
  'audit.baseline': 'Registrou o ponto de partida', 'audit.export': 'Exportou a auditoria', 'audit.prune': 'Apagou registros antigos',
  'monitoring.start': 'Ligou o monitoramento de bloqueios', 'monitoring.stop': 'Desligou o monitoramento de bloqueios',
  'discovery.start': 'Iniciou a coleta de tráfego', 'discovery.stop': 'Parou a coleta de tráfego',
  'discovery.delete': 'Apagou a coleta de tráfego', 'discovery.export': 'Gerou policies da coleta',
};
const OBSERVED = { create: 'Apareceu', update: 'Mudou', delete: 'Sumiu' };
const BADGES = { NetworkPolicy: 'NP', NetworkPolicyProfile: 'NPP', Namespace: 'NS' };

const action = (e) => (e.source === 'observado' ? OBSERVED : ACTIONS)[e.action] ?? e.action;
const when = (e) => h('time', { dateTime: e.time, title: e.time }, new Date(e.time).toLocaleString('pt-BR'));
const subtle = (text) => h('span', { class: 'app-subtle' }, text);
const target = ({ kind, name }) => (!name ? subtle('—') : BADGES[kind] ? resource(BADGES[kind], name) : `${kind} ${name}`);
const result = (e) => (e.source === 'observado' ? label('warning', 'Detectada depois') : label(...(RESULTS[e.result] ?? ['', e.result])));

const filter = { q: '', source: '', result: '', since: '', until: '' };
let data;
function query(extra = {}) {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries({ ...filter, ...extra })) {
    if (v) q.set(k, k === 'since' || k === 'until' ? new Date(v).toISOString() : v);
  }
  return q;
}
const fetchPage = (extra) => api('GET', `audit?${query(extra)}`);
export const load = async () => { data = await fetchPage(); };

function warnings(s) {
  return [
    s.integrity && alert('danger', 'A sequência de registros foi quebrada', `${s.integrity}. Alguém pode ter alterado os arquivos; compare com a cópia nos logs do cluster.`),
    s.writeError && alert('danger', 'A auditoria não está sendo gravada no volume', `${s.writeError}. Os registros continuam saindo nos logs do operador.`),
    !s.persistent && alert('warning', 'Os registros estão só em memória', 'Eles se perdem quando o operador reinicia. Instale com um volume para guardá-los.'),
  ];
}

export function view(seq) {
  if (seq) return viewEvent(seq);
  const status = h('div', { class: 'app-stack' });
  const more = button('Carregar mais antigos', { onclick: run(async () => {
    const next = await fetchPage({ before: String(data.events.at(-1).seq) });
    data = { ...next, events: [...data.events, ...next.events] };
    draw();
  }) });
  const list = table({
    label: 'Registros de auditoria',
    columns: ['Data', 'Usuário', 'Ação', 'Alvo', 'Resultado', 'Origem', { title: '', hidden: 'Detalhes', narrow: true }],
    items: () => data.events,
    row: (e) => [
      when(e), e.actor.user || subtle(e.source === 'observado' ? 'não identificado' : '—'), action(e),
      [target(e.object), e.object.namespace && h('div', {}, resource('NS', e.object.namespace))], result(e), SOURCES[e.source] ?? e.source, link('Detalhes', 'audit', String(e.seq)),
    ],
    empty: 'Nenhum registro com estes filtros.',
  });
  const draw = () => {
    list.draw();
    more.hidden = !data.more;
    status.replaceChildren(...warnings(data.status).filter(Boolean));
    status.hidden = !status.children.length;
  };
  let timer;
  let last = 0;
  const reload = run(async () => {
    const mine = ++last;
    const next = await fetchPage();
    if (mine === last) { data = next; draw(); }
  });
  const set = (key, wait = 0) => (value) => { filter[key] = value; clearTimeout(timer); timer = setTimeout(reload, wait); };
  const choose = (key, text, options) => control(h('select', { 'aria-label': text, onchange: (e) => set(key)(e.target.value) },
    h('option', { value: '' }, text), options.map(([v, t]) => h('option', { value: v, selected: filter[key] === v }, t))));
  const date = (key, text) => h('label', { class: 'app-inline' }, text, control(h('input', { type: 'datetime-local', value: filter[key], onchange: (e) => set(key)(e.target.value) })));
  const download = (format) => () => { location.href = `api/audit/export?${query({ format })}`; };
  draw();
  return page({
    title: 'Auditoria',
    description: 'Quem alterou perfis, NetworkPolicies e acessos, por qual caminho e com qual resultado.',
    actions: [button('Atualizar', { onclick: reload }), menu('Exportar', [
      { text: 'Exportar JSON (registros originais)', onclick: download('jsonl') },
      { text: 'Exportar CSV (planilha)', onclick: download('csv') },
    ])],
  }, status, toolbar(search('Usuário, namespace, nome ou mensagem', set('q', 300), filter.q),
    choose('source', 'Todas as origens', Object.entries(SOURCES)),
    choose('result', 'Todos os resultados', Object.entries(RESULTS).map(([k, [, t]]) => [k, t])),
    date('since', 'De'), date('until', 'Até')), list, more);
}

function viewEvent(seq) {
  const box = h('div', { class: 'app-stack' });
  const show = run(async () => {
    const { events: [e] } = await api('GET', `audit?${new URLSearchParams({ before: String(Number(seq) + 1), limit: '1' })}`);
    if (e?.seq !== Number(seq)) {
      box.replaceChildren(emptyState('Registro não encontrado', 'Ele pode ter sido apagado pela retenção.', button('Voltar para a lista', { onclick: () => go('audit') })));
      return;
    }
    box.replaceChildren(card('Detalhes', {}, details([
      ['Data', when(e)], ['Ação', action(e)], ['Resultado', result(e)], ['Alvo', target(e.object)],
      ['Namespace', e.object.namespace || '—'], ['Usuário', e.actor.user || 'não identificado'], ['Grupos', e.actor.groups?.join(', ') || '—'],
      ['Endereço de origem', e.actor.origin || '—'], ['Origem', SOURCES[e.source] ?? e.source], ['Perfil', e.profile || '—'], ['Mensagem', e.message || '—'],
    ])), ...(e.before || e.after ? [card('O que mudou', {}, diffView(e.before, e.after))] : []));
  });
  show();
  return page({ title: `Registro ${seq}`, breadcrumb: [['Auditoria', 'audit']] }, box);
}

// ---------------------------------------------------------------- diferença

// toYAML escreve JSON como YAML em linhas; textos ficam entre aspas quando há dúvida.
function toYAML(v, pad = '') {
  const plain = (x) => x === null || typeof x !== 'object' || !Object.keys(x).length;
  const scalar = (x) => (typeof x === 'string' && /^[\w./*-]*[A-Za-z][\w./*-]*$/.test(x) ? x : JSON.stringify(x));
  if (plain(v)) return [pad + scalar(v)];
  if (Array.isArray(v)) return v.flatMap((x) => { const [first, ...rest] = toYAML(x, `${pad}  `); return [`${pad}- ${first.trimStart()}`, ...rest]; });
  return Object.entries(v).flatMap(([k, x]) => (plain(x) ? [`${pad}${k}: ${scalar(x)}`] : [`${pad}${k}:`, ...toYAML(x, `${pad}  `)]));
}

// diff devolve [sinal, linha] pela maior subsequência comum.
function diff(a, b) {
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  let end = 0;
  while (end < a.length - start && end < b.length - start && a[a.length - 1 - end] === b[b.length - 1 - end]) end++;
  const [x, y] = [a.slice(start, a.length - end), b.slice(start, b.length - end)];
  const same = (l) => l.map((t) => [' ', t]);
  const middle = [];
  if (x.length * y.length > 4e6) middle.push(...x.map((t) => ['-', t]), ...y.map((t) => ['+', t])); // grande demais para comparar no navegador
  else {
    const len = Array.from({ length: x.length + 1 }, () => new Uint32Array(y.length + 1));
    for (let i = x.length - 1; i >= 0; i--) for (let j = y.length - 1; j >= 0; j--) len[i][j] = x[i] === y[j] ? len[i + 1][j + 1] + 1 : Math.max(len[i + 1][j], len[i][j + 1]);
    let [i, j] = [0, 0];
    while (i < x.length || j < y.length) {
      if (i < x.length && j < y.length && x[i] === y[j]) { middle.push([' ', x[i]]); i++; j++; }
      else if (j >= y.length || (i < x.length && len[i + 1][j] >= len[i][j + 1])) middle.push(['-', x[i++]]);
      else middle.push(['+', y[j++]]);
    }
  }
  return [...same(a.slice(0, start)), ...middle, ...same(a.slice(a.length - end))];
}

// near deixa só as mudanças e três linhas em volta.
function near(lines) {
  const keep = lines.map((_, i) => lines.slice(Math.max(0, i - 3), i + 4).some(([sign]) => sign !== ' '));
  return lines.flatMap((l, i) => (keep[i] ? [l] : i === 0 || keep[i - 1] ? [[' ', '…']] : []));
}

function diffView(before, after) {
  const all = diff(before ? toYAML(before) : [], after ? toYAML(after) : []);
  const lines = before && after ? near(all) : all;
  return h('div', { class: 'pf-v6-c-code-block' }, h('div', { class: 'pf-v6-c-code-block__content' }, h('pre', { class: 'pf-v6-c-code-block__pre', tabIndex: 0, 'aria-label': 'Diferença entre antes e depois' },
    h('code', { class: 'pf-v6-c-code-block__code' }, lines.map(([sign, text]) => h('span', { class: `app-line ${{ '+': 'app-added', '-': 'app-removed' }[sign] ?? ''}` }, `${sign} ${text}`))))));
}
