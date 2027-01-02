// Painel de efetividade: cobertura das policies, bloqueios registrados pelo OVN e desvios desfeitos.
import {
  alert, api, card, check, control, dialog, emptyState, go, h, icon, keepFocus, label, link, notice, onLeave, page, resource, run, search,
  switcher, table, tabs, toolbar,
} from './ui.js';

let data;
let detail;
export const load = async (ns) => {
  if (ns) detail = await api('GET', path(ns));
  else data = await api('GET', 'effectiveness');
};

const REFRESH = 5000;
const path = (ns, action = '') => `effectiveness/${encodeURIComponent(ns)}${action}`;
const number = (n) => n.toLocaleString('pt-BR');
const plural = (n, one, many) => `${number(n)} ${n === 1 ? one : many}`;
const when = (t) => new Date(t).toLocaleString('pt-BR', { dateStyle: 'short', timeStyle: 'short' });
const subtle = (...text) => h('div', { class: 'app-subtle' }, text);
const percent = (n, total) => (total ? Math.floor((100 * n) / total) : 0);

const LIMIT = 'O OVN registra até 20 mensagens por segundo em cada nó, somando todos os namespaces, e o que passar disso se perde.';

// setMonitoring liga ou desliga o registro do OVN. Num namespace da plataforma, confirma antes.
async function setMonitoring({ name, system, policies }, logging, done) {
  const save = async () => {
    const saved = await api('PUT', path(name, '/monitoring'), logging);
    done(saved);
    notice(!saved.enabled ? `Monitoramento desligado em ${name}.`
      : !policies ? `Monitoramento ligado em ${name}. Como não há policy nele, ainda não há o que registrar.`
        : `Monitoramento ligado em ${name}. ${saved.allowed ? 'Bloqueios e liberações' : 'Os bloqueios'} aparecem em alguns segundos.`);
  };
  if (logging.enabled && system) {
    dialog(`Monitorar ${name}?`, h('p', {}, `Este namespace é da plataforma e pode ter muito tráfego. ${LIMIT}`), 'Monitorar', save);
  } else await save();
}

// monitorAll liga ou desliga o monitoramento de vários namespaces, cada um com { name, system, logging }.
export async function monitorAll(namespaces, enabled, done) {
  const save = async () => {
    const failed = [];
    for (const n of namespaces) {
      try {
        n.logging = await api('PUT', path(n.name, '/monitoring'), { enabled, allowed: n.logging.allowed });
      } catch (e) { failed.push(`${n.name} (${e.message})`); }
    }
    done();
    if (failed.length) throw new Error(`O monitoramento não mudou em ${failed.join(', ')}.`);
    notice(`Monitoramento ${enabled ? 'ativado' : 'desativado'} em ${plural(namespaces.length, 'namespace', 'namespaces')}.${enabled ? ' Os bloqueios aparecem em Efetividade.' : ''}`);
  };
  const system = namespaces.filter((n) => n.system).map((n) => n.name);
  if (enabled && system.length) {
    dialog('Monitorar namespaces da plataforma?', h('p', {}, `${system.join(', ')} ${system.length > 1 ? 'são' : 'é'} da plataforma e ${system.length > 1 ? 'podem' : 'pode'} ter muito tráfego. ${LIMIT}`), 'Monitorar', save);
  } else await save();
}

function sourceAlert(source, monitored) {
  return monitored && source.error && alert('warning', 'Os bloqueios podem estar incompletos', `${source.error.charAt(0).toUpperCase()}${source.error.slice(1)}. O painel precisa do OVN-Kubernetes, a rede padrão do OpenShift.`);
}

// refresh repete fn enquanto a tela estiver aberta.
function refresh(fn) {
  const id = setInterval(async () => { try { await fn(); } catch { /* tenta de novo no próximo ciclo */ } }, REFRESH);
  onLeave(() => clearInterval(id));
}

export const view = (admin, ns) => (ns ? viewNamespace(admin, ns) : viewPanel());

// ---------------------------------------------------------------- painel

export const meter = (value, name) => {
  const bar = h('div', { class: 'pf-v6-c-progress__indicator' });
  bar.style.width = `${value}%`;
  return h('div', { class: 'pf-v6-c-progress pf-m-sm pf-m-singleline' }, h('div', { class: 'pf-v6-c-progress__bar', role: 'progressbar', 'aria-label': name, 'aria-valuemin': '0', 'aria-valuemax': '100', 'aria-valuenow': String(value) }, bar));
};
export const tile = (name, value, ...body) => h('div', { class: 'pf-v6-c-card app-tile' }, h('div', { class: 'pf-v6-c-card__body' },
  h('h2', { class: 'app-tile-name' }, name), h('div', { class: 'app-tile-value' }, value), body));

function coverageTile(name, key, action) {
  const { total, baseline } = data;
  const now = percent(total[key], total.pods);
  const before = baseline && percent(baseline[key], baseline.pods);
  return tile(name, total.pods ? `${now}%` : '—', total.pods > 0 && meter(now, name),
    subtle(total.pods ? `${number(total[key])} de ${plural(total.pods, 'pod', 'pods')} de aplicação só ${action} o que uma policy libera` : 'Nenhum pod de aplicação em execução'),
    baseline && subtle(`Na primeira medição, em ${when(baseline.time)}: ${before}%`));
}

const duration = (s) => (s < 1 ? 'menos de 1 segundo' : s < 120 ? `${Math.round(s)} segundos` : `${Math.round(s / 60)} minutos`);

function tiles() {
  const monitored = data.namespaces.filter((n) => n.logging.enabled);
  const blocked = data.namespaces.reduce((sum, n) => sum + n.blocked, 0);
  const { drift } = data;
  return [
    coverageTile('Entrada protegida', 'ingress', 'recebem'),
    coverageTile('Saída protegida', 'egress', 'enviam'),
    tile('Bloqueios nas últimas 24 horas', monitored.length || blocked ? number(blocked) : '—',
      subtle(monitored.length ? `Registrados em ${plural(monitored.length, 'namespace monitorado', 'namespaces monitorados')}` : 'Ligue o monitoramento de um namespace, na lista abaixo, para ver o que as policies bloqueiam')),
    drift && tile(`Alterações desfeitas em ${drift.days} dias`, number(drift.restored),
      subtle(drift.restored ? 'Alguém mudou uma policy por fora do perfil e o operador a restaurou' : 'Nenhuma policy de perfil foi mudada por fora'),
      drift.seconds !== undefined && subtle(`Tempo mediano até corrigir: ${duration(drift.seconds)}`),
      drift.denied > 0 && subtle(`${plural(drift.denied, 'tentativa recusada', 'tentativas recusadas')} antes de mudar`)),
    tile('Policies mantidas pelo operador', number(data.managed),
      subtle(data.managed ? `Definidas em ${plural(data.profiles, 'perfil', 'perfis')}. Sem o operador, cada uma seria criada e corrigida à mão` : 'Nenhum perfil aplicado')),
  ].filter(Boolean);
}

const LEVELS = { all: ['success', 'Protegida'], some: ['warning', 'Parcial'], none: ['danger', 'Aberta'] };
function coverageLabel(n, key) {
  if (!n.pods) return h('span', { class: 'app-subtle' }, 'Sem pods');
  const [kind, text] = LEVELS[n[key] === n.pods ? 'all' : n[key] ? 'some' : 'none'];
  return label(kind, n[key] && n[key] < n.pods ? `${text}: ${n[key]} de ${n.pods}` : text, `${n[key]} de ${plural(n.pods, 'pod', 'pods')}`);
}

function testCell(n) {
  const { first, last } = n;
  if (!last) return h('span', { class: 'app-subtle' }, 'Não testado');
  const result = (t) => `${t.blocked} de ${t.checks} bloqueadas`;
  const wrong = (last.shouldBlock - last.didBlock) + (last.shouldPass - last.didPass);
  return [
    first.time === last.time ? result(last) : [`Antes: ${result(first)}`, h('br'), `Agora: ${result(last)}`],
    subtle(wrong ? `${plural(wrong, 'conexão contrariou', 'conexões contrariaram')} as policies` : 'Tudo conforme as policies'),
  ];
}

const HELP = [
  ['Entrada e saída protegidas', 'Um pod está protegido quando só passa o que uma policy libera. Se nenhuma policy vale para ele, ou se uma delas libera tudo, ele está aberto. Protegido não quer dizer que a regra é boa: confira o que ela libera.'],
  ['Bloqueios', 'São pacotes que as policies barraram nas últimas 24 horas. Um bloqueio pode ser um ataque contido, uma aplicação mal configurada ou um acesso legítimo que falta liberar. Clique no namespace para ver quem tentou falar com quem.'],
  ['Por que o número é aproximado', 'O OVN registra até 20 mensagens por segundo em cada nó, no padrão do OpenShift, e uma conexão bloqueada tenta de novo algumas vezes. Use o número para comparar períodos, não como contagem exata.'],
  ['Testes', 'Mostram quantas conexões reais foram bloqueadas no primeiro e no último teste. Teste antes e depois de aplicar um perfil para provar a diferença.'],
];

const filter = { text: '', type: 'app' };
function viewPanel() {
  const title = 'Efetividade';
  const description = 'O que as policies protegem, o que elas bloquearam e o que mudou desde o início.';
  if (!data.namespaces.length) return page({ title, description }, emptyState('Nenhum namespace disponível', 'Você precisa gerenciar as NetworkPolicies de um namespace para medir a efetividade delas.'));
  const top = h('div', { class: 'app-tiles' });
  const warnings = h('div', { class: 'app-stack' });
  const list = table({
    label: 'Efetividade por namespace',
    columns: [
      { title: 'Namespace', sort: (n) => n.name }, { title: 'Monitorar', sort: (n) => (n.logging.enabled ? 0 : 1) },
      { title: 'Entrada', sort: (n) => (n.pods ? n.ingress / n.pods : 2) }, { title: 'Saída', sort: (n) => (n.pods ? n.egress / n.pods : 2) },
      { title: 'Bloqueios', sort: (n) => n.blocked }, 'Conexões testadas',
    ],
    items: () => data.namespaces.filter((n) => n.name.includes(filter.text) && (filter.type === 'all' || n.system === (filter.type === 'system'))),
    row: (n) => [
      [resource('NS', link(n.name, 'effectiveness', n.name)), subtle(n.profiles?.length ? `Perfil ${n.profiles.join(', ')}` : n.policies ? `${plural(n.policies, 'policy', 'policies')} sem perfil` : 'Sem policies')],
      switcher(`Monitorar os bloqueios de ${n.name}`, { hideText: true, checked: n.logging.enabled, onchange: async (e) => {
        const input = e.currentTarget;
        const enabled = input.checked;
        input.checked = !enabled; // só muda depois de gravar
        await run(() => setMonitoring(n, { enabled, allowed: n.logging.allowed }, (saved) => { n.logging = saved; draw(); }))(e);
      } }),
      coverageLabel(n, 'ingress'), coverageLabel(n, 'egress'),
      n.blocked || (n.logging.enabled && n.policies) ? number(n.blocked) : h('span', { class: 'app-subtle' }, n.logging.enabled ? 'À espera de uma policy' : '—'), testCell(n),
    ],
  });
  const draw = () => {
    top.replaceChildren(...tiles());
    warnings.replaceChildren(...[
      sourceAlert(data.source, data.namespaces.some((n) => n.logging.enabled)),
      data.all && !data.persistent && alert('info', 'A primeira medição fica só em memória', 'O operador está sem volume. Depois de um reinício, a comparação recomeça do ponto em que o cluster estiver.'),
    ].filter(Boolean));
    warnings.hidden = !warnings.children.length;
    list.draw();
  };
  draw();
  refresh(async () => { if (!list.contains(document.activeElement)) { await load(); draw(); } });
  return page({ title, description }, warnings, top,
    card('Namespaces', {}, toolbar(search('Filtrar por nome', (v) => { filter.text = v; list.draw(); }, filter.text),
      control(h('select', { 'aria-label': 'Tipo de namespace', onchange: (e) => { filter.type = e.target.value; list.draw(); } },
        [['app', 'Aplicações'], ['system', 'Plataforma'], ['all', 'Todos']].map(([v, t]) => h('option', { value: v, selected: v === filter.type }, t))))), list),
    card('Como ler este painel', {}, h('dl', { class: 'app-help' }, HELP.map(([k, v]) => h('div', {}, h('dt', {}, k), h('dd', {}, v))))));
}

// ---------------------------------------------------------------- namespace

const KINDS = { Deployment: 'D', StatefulSet: 'SS', DaemonSet: 'DS', DeploymentConfig: 'DC', ReplicaSet: 'RS', Job: 'J', CronJob: 'CJ', Pod: 'P', Node: 'N' };
function peer(p, ns) {
  const name = p.kind ? (KINDS[p.kind] ? resource(KINDS[p.kind], p.name) : `${p.kind} ${p.name}`) : h('code', {}, p.name);
  const where = p.kind === 'Node' ? 'nó do cluster' : p.namespace ? (p.namespace === ns ? 'neste namespace' : `namespace ${p.namespace}`) : p.public ? 'internet' : 'IP interno não identificado';
  return h('span', { class: 'app-peer' }, name, subtle(where));
}

function reason(r) {
  const dir = r.direction === 'Ingress' ? 'entrada' : 'saída';
  if (r.firewall) return `Regra do EgressFirewall ${r.allowed ? 'libera' : 'bloqueia'}`;
  if (r.allowed) return r.policy ? [`Liberada por `, resource('NP', r.policy)] : 'Liberada';
  return `Nenhuma policy libera esta ${dir}`;
}

const SVG = 'http://www.w3.org/2000/svg';
function svg(tag, props, ...children) {
  const el = document.createElementNS(SVG, tag);
  for (const [k, v] of Object.entries(props)) el.setAttribute(k, v);
  el.append(...children);
  return el;
}
const nice = (max) => { const p = 10 ** Math.floor(Math.log10(max)); return [1, 2, 5, 10].map((m) => m * p).find((v) => v >= max); };

// chart desenha uma coluna por hora: bloqueios na base e, se registradas, liberações em cima.
function chart(hours, allowed) {
  const [W, H, left, bottom, top] = [960, 180, 48, 22, 8];
  const plot = H - bottom - top;
  const max = nice(Math.max(4, ...hours.map((x) => x.blocked + (allowed ? x.allowed : 0))));
  const step = (W - left) / hours.length;
  const y = (v) => (v / max) * plot;
  const base = H - bottom;
  const hour = (t) => `${String(new Date(t).getHours()).padStart(2, '0')}h`;
  const tip = h('div', { class: 'app-chart-tip', hidden: true });
  const column = (x, from, value, kind, rounded) => {
    const height = Math.max(2, y(value) - (from ? 2 : 0));
    const [w, r] = [Math.min(24, step * 0.6), rounded ? Math.min(4, height) : 0];
    const bottomY = base - y(from) - (from ? 2 : 0);
    return svg('path', { class: `app-bar-${kind}`, d: `M${x},${bottomY}v${-(height - r)}q0,${-r} ${r},${-r}h${w - 2 * r}q${r},0 ${r},${r}v${height - r}z` });
  };
  const box = h('div', { class: 'app-chart' });
  const el = svg('svg', { viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': `Registros por hora nas últimas 24 horas: ${number(hours.reduce((s, x) => s + x.blocked, 0))} bloqueios` },
    ...[0, max / 2, max].flatMap((v) => [
      svg('line', { class: 'app-grid', x1: left, x2: W, y1: base - y(v), y2: base - y(v) }),
      svg('text', { class: 'app-axis', x: left - 8, y: base - y(v) + 4, 'text-anchor': 'end' }, number(v)),
    ]),
    ...hours.flatMap((x, i) => {
      const at = left + i * step + (step - Math.min(24, step * 0.6)) / 2;
      const free = allowed ? x.allowed : 0;
      const hit = svg('rect', { class: 'app-hit', x: left + i * step, y: top, width: step, height: plot });
      hit.addEventListener('pointerenter', () => {
        tip.replaceChildren(h('strong', {}, `${hour(x.time)} às ${hour(new Date(x.time).getTime() + 3600e3)}`), h('div', {}, plural(x.blocked, 'bloqueio', 'bloqueios')), ...(allowed ? [h('div', {}, plural(x.allowed, 'liberação', 'liberações'))] : []));
        tip.hidden = false;
        tip.style.left = `${Math.min(85, ((left + (i + 0.5) * step) / W) * 100)}%`;
      });
      hit.addEventListener('pointerleave', () => { tip.hidden = true; });
      return [
        x.blocked > 0 && column(at, 0, x.blocked, 'blocked', !free), free > 0 && column(at, x.blocked, free, 'allowed', true),
        i % 3 === 2 && svg('text', { class: 'app-axis', x: left + (i + 0.5) * step, y: H - 4, 'text-anchor': 'middle' }, i === hours.length - 1 ? 'agora' : hour(x.time)), hit,
      ].filter(Boolean);
    }));
  box.append(el, tip);
  return [allowed && h('div', { class: 'app-legend' }, h('span', { class: 'app-key-blocked' }, 'Bloqueadas'), h('span', { class: 'app-key-allowed' }, 'Liberadas')), box];
}

function viewNamespace(admin, ns) {
  let show = 'blocked';
  let text = '';
  const status = h('div', { class: 'app-stack' });
  const summary = h('div', { class: 'app-stack' });
  const list = table({
    label: 'Conexões registradas',
    columns: ['Quem tentou', { title: '', hidden: 'Sentido', narrow: true }, 'Com quem', { title: 'Porta', sort: (r) => r.port ?? 0 }, 'Por quê', { title: 'Registros', sort: (r) => r.count }, { title: 'Última vez', sort: (r) => r.last }],
    items: () => detail.view.rows.filter((r) => r.allowed === (show === 'allowed')
      && `${r.local.name} ${r.peer.name} ${r.peer.namespace ?? ''} ${r.port ?? ''} ${r.policy ?? ''}`.toLowerCase().includes(text)),
    row: (r) => {
      const [from, to] = r.direction === 'Ingress' ? [r.peer, r.local] : [r.local, r.peer];
      return [peer(from, ns), h('span', { class: `app-arrow-${show}`, title: r.allowed ? 'passou' : 'bloqueada' }, icon(r.allowed ? 'chevron' : 'close')), peer(to, ns),
        r.port ? `${r.port}/${r.protocol}` : r.protocol, reason(r), number(r.count), when(r.last)];
    },
    empty: 'Nenhum registro nas últimas 24 horas.',
  });
  const switches = h('div', { class: 'app-actions' });
  const change = (logging) => async (e) => {
    const input = e.currentTarget;
    input.checked = !input.checked; // só muda depois de gravar
    await run(() => setMonitoring(detail, logging(), (saved) => { detail.logging = saved; draw(); }))(e);
  };
  const views = h('div');
  const drawTabs = () => keepFocus(views, () => views.replaceChildren(tabs('Conexões', [['blocked', `Bloqueadas (${number(detail.view.blocked)})`], ['allowed', `Liberadas (${number(detail.view.allowed)})`]], show, (k) => { show = k; drawTabs(); list.draw(); })));
  const empty = h('div');
  const connections = card('Conexões registradas', {}, h('p', { class: 'app-subtle' }, 'Se um bloqueio era de um acesso legítimo, libere-o no perfil ou na policy do namespace. Se você não reconhece a origem, investigue: a policy conteve a tentativa.'),
    views, toolbar(search('Filtrar por nome, IP ou porta', (v) => { text = v; list.draw(); })), list);
  function draw() {
    const { logging, policies, view: v, source } = detail;
    keepFocus(switches, () => switches.replaceChildren(
      switcher('Monitorar bloqueios', { checked: logging.enabled, onchange: change(() => ({ enabled: !detail.logging.enabled, allowed: detail.logging.allowed })) }),
      ...(logging.enabled ? [check('Registrar também o que é liberado', { checked: logging.allowed, onchange: change(() => ({ enabled: true, allowed: !detail.logging.allowed })) })] : [])));
    status.replaceChildren(...[
      logging.invalid && alert('danger', 'A anotação deste namespace é inválida', 'O OVN a ignora, total ou parcialmente. Desligue e ligue o monitoramento para corrigi-la.'),
      sourceAlert(source, logging.enabled),
      !logging.enabled && (v.blocked > 0 || v.allowed > 0) && alert('info', 'O monitoramento está desligado', 'Os registros abaixo são de quando ele estava ligado e somem depois de 24 horas.'),
      logging.enabled && !policies && alert('info', 'Monitoramento ligado, à espera de uma policy', 'Este namespace não tem NetworkPolicy: tudo passa, e o OVN só registra o que uma policy avalia. Assim que houver uma, os registros aparecem aqui. ', admin && link('Aplicar um perfil', 'namespaces')),
      logging.enabled && policies && !v.blocked && !v.allowed && alert('success', 'Nenhum bloqueio até agora', 'O monitoramento está ligado e nada foi barrado nas últimas 24 horas.'),
      v.skipped && alert('warning', 'Há conexões demais para detalhar', `${number(v.skipped)} registros entraram só no total. Muitas origens diferentes podem indicar uma varredura.`),
      v.hidden && alert('info', `A lista mostra as ${number(v.rows.length)} conexões mais frequentes`, `Outras ${number(v.hidden)} ficaram de fora.`),
    ].filter(Boolean));
    status.hidden = !status.children.length;
    const any = v.blocked > 0 || v.allowed > 0;
    const worst = v.rows.find((r) => !r.allowed);
    const who = (p) => (p.namespace && p.namespace !== ns ? `${p.name} (${p.namespace})` : p.name);
    const sentence = worst && (worst.direction === 'Ingress'
      ? `${who(worst.peer)} tentou entrar em ${who(worst.local)}` : `${who(worst.local)} tentou sair para ${who(worst.peer)}`);
    summary.replaceChildren(...(any ? [card('Últimas 24 horas', {},
      h('p', {}, h('strong', {}, plural(v.blocked, 'bloqueio registrado', 'bloqueios registrados'), '.'), worst && ` O mais frequente: ${sentence}${worst.port ? `, na porta ${worst.port}` : ''}.`),
      chart(v.hours, v.allowed > 0))] : []));
    empty.replaceChildren(...(!logging.enabled && !any ? [emptyState('O monitoramento está desligado',
      'Ligue-o para ver o que as policies deste namespace bloqueiam, com a origem, o destino e a porta. As aplicações não são afetadas: só uma anotação muda no namespace.')] : []));
    connections.hidden = !any;
    drawTabs();
    list.draw();
  }
  draw();
  refresh(async () => { await load(ns); if (!switches.contains(document.activeElement)) draw(); });
  return page({ title: ns, badge: 'NS', breadcrumb: [['Efetividade', 'effectiveness']], actions: switches }, status, summary, empty, connections);
}
