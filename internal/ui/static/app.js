// Interface do netpol-operator. Sem dependências nem etapa de build.
import {
  $, alert, api, button, card, check, columns, control, datalist, details, dialog, emptyState, errorState, field, footer, form, go, h, href,
  keepFocus, label, labels, leave, link, menu, notice, page, removable, resource, run, search, table, tabs, toolbar, yamlView,
} from './ui.js';
import { DEFAULT_KEY, STATES, modeText, scope, stateLabel } from './status.js';
import * as discovery from './discovery.js';
import * as audit from './audit.js';
import * as tests from './tests.js';
import * as effectiveness from './effectiveness.js';
import * as help from './help.js';
import * as home from './home.js';
import { viewProfile } from './profile.js';

const state = { me: null, cluster: null, profiles: [], policies: [], selected: new Set(), edit: null, saved: null, draft: null };
const NS_LABEL = 'kubernetes.io/metadata.name';
// Os filtros ficam guardados enquanto a página está aberta, para quem abre um item e volta.
const filters = { profiles: '', namespaces: '', type: 'app', policies: '', policiesType: 'app', services: '' };
// typeFilter escolhe entre os namespaces de aplicação e os da plataforma. key é o filtro em que ele guarda a escolha.
const TYPES = [['app', 'Aplicações'], ['system', 'Plataforma'], ['all', 'Todos']];
const typeFilter = (key, onchange) => control(h('select', { 'aria-label': 'Tipo de namespace', onchange: (e) => { filters[key] = e.target.value; onchange(); } },
  TYPES.map(([v, t]) => h('option', { value: v, selected: v === filters[key] }, t))));
const ofType = (key, system) => filters[key] === 'all' || system === (filters[key] === 'system');

// ---------------------------------------------------------------- regras

const nsSel = (name) => ({ matchLabels: { [NS_LABEL]: name } });
const tcp = (...ports) => ports.map((port) => ({ protocol: 'TCP', port }));
const INGRESS = {
  same: ['Pods do mesmo namespace', () => ({ from: [{ podSelector: {} }] })],
  router: ['Router do OpenShift', () => ({ from: [{ namespaceSelector: { matchLabels: { 'policy-group.network.openshift.io/ingress': '' } } }] })],
  host: ['Componentes em host network', () => ({ from: [{ namespaceSelector: { matchLabels: { 'policy-group.network.openshift.io/host-network': '' } }, podSelector: {} }] })],
  monitoring: ['Monitoramento da plataforma', () => ({ from: [{ namespaceSelector: nsSel('openshift-monitoring') }] })],
  uwm: ['Monitoramento de aplicações', () => ({ from: [{ namespaceSelector: nsSel('openshift-user-workload-monitoring') }] })],
};
const EGRESS = {
  dns: ['DNS do cluster', () => {
    const ocp = state.cluster.facts.openshift;
    const port = ocp ? 5353 : 53;
    return {
      to: [{
        namespaceSelector: nsSel(ocp ? 'openshift-dns' : 'kube-system'),
        podSelector: { matchLabels: ocp ? { 'dns.operator.openshift.io/daemonset-dns': 'default' } : { 'k8s-app': 'kube-dns' } },
      }],
      ports: [{ protocol: 'UDP', port }, { protocol: 'TCP', port }],
    };
  }],
  same: ['Pods do mesmo namespace', () => ({ to: [{ podSelector: {} }] })],
};
const CLUSTER_EGRESS = {
  ExternalNetworks: ['Redes externas', 'Tudo fora do cluster. Bloqueia pods, Services, nós e API; o operador calcula os IPs e fecha a porta da API em qualquer endereço.'],
  Routes: ['Rotas do cluster (80 e 443)', 'Acesso às rotas *.apps pelo router; o operador calcula os IPs.'],
  APIServer: ['API do cluster', 'Só para aplicações que falam com a API do Kubernetes; o operador calcula os IPs.'],
};

const labelsText = (sel) => [
  ...Object.entries(sel?.matchLabels ?? {}).map(([k, v]) => (v === '' ? k : `${k}=${v}`)),
  ...(sel?.matchExpressions ?? []).map((e) => `${e.key} ${e.operator} ${(e.values ?? []).join(', ')}`.trim()),
].join(', ');
function peerText(p) {
  if (p.ipBlock) return p.ipBlock.cidr + (p.ipBlock.except?.length ? ` exceto ${p.ipBlock.except.join(', ')}` : '');
  const pods = labelsText(p.podSelector);
  if (!p.namespaceSelector) return pods ? `pods ${pods} do mesmo namespace` : 'pods do mesmo namespace';
  const name = p.namespaceSelector.matchLabels?.[NS_LABEL];
  const ns = labelsText(p.namespaceSelector);
  return (name ? `namespace ${name}` : ns ? `namespaces com ${ns}` : 'todos os namespaces') + (pods ? `, pods ${pods}` : '');
}
function ruleText(rule, dir) {
  const peers = rule[dir] ?? [];
  const known = Object.values(dir === 'from' ? INGRESS : dir === 'to' && state.cluster ? EGRESS : {})
    .find(([, make]) => JSON.stringify(sortKeys(make())) === JSON.stringify(sortKeys(rule)));
  const ports = (rule.ports ?? []).map((p) => `${p.port ?? 'todas'}${p.endPort ? `-${p.endPort}` : ''}/${p.protocol ?? 'TCP'}`).join(', ');
  const text = peers.length ? peers.map(peerText).join(' ou ') : dir === 'from' ? 'qualquer origem' : 'qualquer destino';
  return { title: known?.[0], text: text + (ports ? ` · portas ${ports}` : ' · todas as portas') };
}
function sortKeys(v) {
  if (Array.isArray(v)) return v.map(sortKeys);
  if (v && typeof v === 'object') return Object.fromEntries(Object.keys(v).sort().map((k) => [k, sortKeys(v[k])]));
  return v;
}
function parseLabels(text) {
  const out = {};
  for (const part of text.split(',').map((s) => s.trim()).filter(Boolean)) {
    const i = part.indexOf('=');
    if (i < 1) throw new Error(`Label inválido: "${part}". Use chave=valor.`);
    out[part.slice(0, i).trim()] = part.slice(i + 1).trim();
  }
  return out;
}
function parsePorts(text) {
  return text.split(',').map((s) => s.trim()).filter(Boolean).map((s) => {
    const m = /^(\d+)(?:-(\d+))?(?:\/(tcp|udp|sctp))?$/i.exec(s);
    if (!m) throw new Error(`Porta inválida: "${s}". Exemplos: 8080, 53/UDP, 8000-8100.`);
    return { protocol: (m[3] ?? 'TCP').toUpperCase(), port: +m[1], ...(m[2] && { endPort: +m[2] }) };
  });
}

const newPolicy = {
  ingress: () => ({ name: 'entrada', spec: { podSelector: {}, policyTypes: ['Ingress'], ingress: Object.values(INGRESS).map(([, make]) => make()) } }),
  egress: () => ({
    name: 'saida',
    spec: { podSelector: {}, policyTypes: ['Egress'], egress: [EGRESS.dns[1](), EGRESS.same[1]()] },
    clusterEgress: [{ type: 'ExternalNetworks', nodeMatch: 'MachineNetwork' }, { type: 'Routes' }],
  }),
  empty: () => ({ name: 'policy', spec: { podSelector: {}, policyTypes: ['Ingress'] } }),
};

// ---------------------------------------------------------------- telas

// Cada tela entra no menu por aqui. group é o título da seção do menu; show diz se o usuário a vê;
// load busca os dados; view(...partes) recebe o resto do endereço e devolve page(...). Sem group, a tela fica fora do menu.
const loadAdmin = async () => {
  [state.cluster, state.profiles, state.policies] = await Promise.all([api('GET', 'cluster'), api('GET', 'profiles'), api('GET', 'policies')]);
};
const admin = () => state.me.admin;
const SCREENS = {
  home: { group: 'Início', title: 'Visão geral', show: admin, load: () => home.load(state.me), view: () => home.view(state.me) },
  profiles: { group: 'Políticas de rede', title: 'Perfis', show: admin, load: loadAdmin, view: viewProfiles },
  namespaces: { group: 'Políticas de rede', title: 'Namespaces', show: admin, load: loadAdmin, view: viewNamespaces },
  policies: { group: 'Políticas de rede', title: 'Policies em uso', show: () => true, load: async () => { state.policies = await api('GET', 'policies'); }, view: viewPolicies },
  tests: { group: 'Políticas de rede', title: 'Testes', show: () => admin() && state.me.policyTests, load: tests.load, view: tests.view },
  cluster: { group: 'Rede do cluster', title: 'Endereços e Services', show: admin, load: loadAdmin, view: viewCluster },
  discovery: { group: 'Rede do cluster', title: 'Descoberta de tráfego', show: () => state.me.discovery, load: discovery.load, view: (ns) => discovery.view(admin() && openDraft, ns) },
  effectiveness: { group: 'Segurança', title: 'Efetividade', show: () => state.me.effectiveness, load: effectiveness.load, view: (ns) => effectiveness.view(admin(), ns) },
  audit: { group: 'Segurança', title: 'Auditoria', show: () => state.me.audit, load: audit.load, view: audit.view },
  help: { title: 'Ajuda', show: () => true, load: async () => { state.me = await api('GET', 'me'); }, view: () => help.view(state.me) },
};

const route = () => location.hash.replace(/^#\/?/, '').split('/').filter(Boolean).map(decodeURIComponent);
const visible = () => Object.entries(SCREENS).filter(([, s]) => s.show());

// drawNav marca a tela atual no menu. Ele aparece mesmo quando a tela não carrega.
function drawNav(key) {
  const groups = Object.groupBy(visible().filter(([, s]) => s.group), ([, s]) => s.group);
  $('nav').replaceChildren(...Object.entries(groups).map(([group, list], i) => h('section', { class: 'pf-v6-c-nav__section', 'aria-labelledby': `nav-${i}` },
    h('h2', { class: 'pf-v6-c-nav__section-title', id: `nav-${i}` }, group),
    h('ul', { class: 'pf-v6-c-nav__list', role: 'list' }, list.map(([k, s]) => h('li', { class: 'pf-v6-c-nav__item' },
      h('a', { class: `pf-v6-c-nav__link ${k === key ? 'pf-m-current' : ''}`, 'aria-current': k === key && 'page', href: href(k) }, h('span', { class: 'pf-v6-c-nav__link-text' }, s.title))))))));
}

let opening = 0;
let shown = null; // o endereço da tela aberta
const scrolls = new Map(); // onde a pessoa estava em cada lista
async function open() {
  const seq = ++opening;
  const [key = visible()[0][0], ...args] = route();
  const screen = SCREENS[key];
  if (!screen?.show()) { location.replace('#/'); return; }
  $('sidebar').classList.remove('pf-m-expanded');
  let content;
  try {
    await screen.load(...args);
  } catch (e) {
    if (seq === opening) notice('');
    content = page({ title: screen.title }, errorState(e, run(open)));
  }
  if (seq !== opening) return; // o usuário já foi para outra tela
  leave();
  state.edit = null;
  document.title = `${screen.title} · Perfis de rede`;
  keepFocus($('nav'), () => drawNav(key));
  const from = shown;
  const to = href(key, ...args);
  if (from) scrolls.set(from, $('main').scrollTop);
  shown = to;
  $('main').replaceChildren(...(content ?? screen.view(...args)));
  // Quem volta de um item continua na altura da lista em que estava.
  $('main').scrollTop = from?.startsWith(`${to}/`) || from === to ? scrolls.get(to) ?? 0 : 0;
  if (from && !$('dialog').open) $('main').querySelector('h1')?.focus({ preventScroll: true });
}

const none = (text = '—') => h('span', { class: 'app-subtle' }, text);
const notFound = (title, ...back) => page({ title }, emptyState('Não encontrado', 'O item não existe mais ou você não tem acesso a ele.', link('Voltar para a lista', ...back)));

// openDraft abre no editor um perfil que ainda não foi gravado.
function openDraft(profile) { state.draft = profile; go('profiles', '~new'); }

function viewProfiles(name, action) {
  if (name === '~new') {
    const { draft } = state;
    state.draft = null;
    const same = draft && state.profiles.find((x) => x.metadata.name === draft.metadata.name);
    if (same) {
      draft.metadata.resourceVersion = same.metadata.resourceVersion;
      notice(`O perfil ${draft.metadata.name} já existe. Salvar substitui o conteúdo dele e o deixa em simulação.`);
    }
    return viewEditor(draft, !!draft);
  }
  if (name) {
    const p = state.profiles.find((x) => x.metadata.name === name);
    if (!p) return notFound(name, 'profiles');
    return action === 'edit' ? viewEditor(p) : viewProfile(p, { effectiveness: state.me.effectiveness, remove: confirmDelete });
  }
  const create = button('Criar perfil', { variant: 'primary', onclick: () => go('profiles', '~new') });
  const description = 'Um perfil reúne NetworkPolicies e vale para os namespaces que você listar nele.';
  if (!state.profiles.length) return page({ title: 'Perfis', description }, emptyState('Nenhum perfil ainda', 'Crie o primeiro. Ele começa em simulação e não altera nada até você mandar aplicar.', create));
  const list = table({
    label: 'Perfis',
    columns: [{ title: 'Nome', sort: (p) => p.metadata.name }, 'Vale para', { title: 'Policies', sort: (p) => p.spec.policies.length }, { title: 'Modo', sort: (p) => p.spec.mode ?? '' }, 'Situação nos namespaces', { title: '', narrow: true }],
    items: () => state.profiles.filter((p) => p.metadata.name.includes(filters.profiles)),
    row: (p) => {
      const { spec } = p;
      const ns = p.status?.namespaces ?? [];
      return [
        [resource('NPP', link(p.metadata.name, 'profiles', p.metadata.name)), h('div', { class: 'app-subtle' }, spec.description)],
        scope(p) ?? none(),
        String(spec.policies.length),
        modeText(p),
        ns.length ? labels(Object.entries(Object.groupBy(ns, (n) => n.state)).map(([s, l]) => stateLabel(s, `${STATES[s][1]}: ${l.length}`, l.map((n) => `${n.name}${n.message ? `: ${n.message}` : ''}`).join('\n')))) : none(),
        menu(`Ações de ${p.metadata.name}`, [
          { text: 'Editar perfil', onclick: () => go('profiles', p.metadata.name, 'edit') },
          { text: 'Excluir perfil', danger: true, onclick: run(() => confirmDelete(p)) },
        ]),
      ];
    },
  });
  return page({ title: 'Perfis', description, actions: create }, toolbar(search('Filtrar por nome', (v) => { filters.profiles = v; list.draw(); }, filters.profiles)), list);
}

// impactList diz quais namespaces mudam. Só aparecem as situações que ocorrem.
const count = (n) => (n === 1 ? '1 namespace' : `${n} namespaces`);
const impactList = (impact) => [
  ['add', (n) => `${count(n)} ${n === 1 ? 'passa' : 'passam'} a ter as policies deste perfil`, 'O que elas não liberam fica bloqueado.'],
  ['update', (n) => `${count(n)} ${n === 1 ? 'terá' : 'terão'} as policies atualizadas`],
  ['remove', (n) => `${count(n)} ${n === 1 ? 'deixa' : 'deixam'} de ter as policies deste perfil`, 'O tráfego que só elas bloqueavam fica liberado.'],
].filter(([key]) => impact[key].length).map(([key, title, text]) => h('section', { class: 'app-stack app-impact', 'data-impact': key },
  h('h2', { class: 'pf-v6-c-title pf-m-md' }, title(impact[key].length)), text && h('p', { class: 'app-subtle' }, text),
  h('ul', { class: 'app-labels', role: 'list' }, impact[key].map((n) => h('li', {}, resource('NS', n.name))))));
const changes = (impact) => impact.add.length + impact.update.length + impact.remove.length;

// confirmImpact mostra o que muda no cluster e só grava depois do sim. Sem mudança no cluster, grava direto.
async function confirmImpact(title, action, impact, save, extra = []) {
  if (!changes(impact) && !extra.length) { await save(); return; }
  const system = [...impact.add, ...impact.update].filter((n) => n.system).map((n) => n.name);
  dialog(title, [
    system.length > 0 && alert('warning', 'Há namespaces de sistema nesta lista', `${system.join(', ')}: uma policy errada ali pode afetar o cluster inteiro.`),
    extra, impactList(impact), impact.note && alert('info', 'As mudanças podem estar incompletas', impact.note),
  ].filter(Boolean), action, save, { danger: system.length > 0 || impact.remove.length > 0 || extra.length > 0 });
}
const keptText = (impact) => (impact.kept.length ? ` Em simulação nada muda: as policies que ele já aplicou em ${count(impact.kept.length)} continuam valendo.` : '');

async function confirmDelete(p) {
  const impact = await api('GET', `profiles/${encodeURIComponent(p.metadata.name)}/impact`);
  dialog(`Excluir o perfil ${p.metadata.name}?`,
    changes(impact) ? impactList(impact) : h('p', {}, 'Ele não tem policies em nenhum namespace.'),
    'Excluir', async () => { await api('DELETE', `profiles/${encodeURIComponent(p.metadata.name)}`); go('profiles'); notice(`Perfil ${p.metadata.name} excluído.`); }, { danger: true });
}

function viewNamespaces() {
  const byNs = {};
  for (const p of state.profiles) for (const n of p.status?.namespaces ?? []) (byNs[n.name] ??= []).push({ ...n, profile: p.metadata.name });
  const existing = new Set(state.cluster.namespaces.map((n) => n.name));
  for (const n of state.selected) if (!existing.has(n)) state.selected.delete(n); // excluído enquanto estava selecionado
  const shownNow = () => state.cluster.namespaces.filter((n) => n.name.includes(filters.namespaces) && ofType('type', n.system));
  const selection = h('section', { class: 'app-selection', 'aria-label': 'Namespaces selecionados' });
  // Esta caixa vale só para as linhas que o filtro mostra.
  const all = check(' ', { onchange: (e) => { for (const n of shownNow()) state.selected[e.target.checked ? 'add' : 'delete'](n.name); updateCount(); list.draw(); } });
  const box = all.querySelector('input');
  const monitoring = state.me.effectiveness;
  // O botão liga o monitoramento e só passa a desligar quando todos os selecionados já o têm.
  const chosen = () => state.cluster.namespaces.filter((n) => state.selected.has(n.name));
  const allMonitored = () => chosen().length > 0 && chosen().every((n) => n.logging.enabled);
  const monitor = button('Ativar monitoramento', { onclick: run(async () => {
    if (!chosen().length) throw new Error('Selecione ao menos um namespace.');
    const enabled = !allMonitored();
    await effectiveness.monitorAll(chosen().filter((n) => n.logging.enabled !== enabled), enabled, () => { state.selected.clear(); updateCount(); list.draw(); });
  }) });
  const updateCount = () => {
    const rows = shownNow();
    const marked = rows.filter((n) => state.selected.has(n.name)).length;
    box.checked = rows.length > 0 && marked === rows.length;
    box.indeterminate = marked > 0 && marked < rows.length;
    box.disabled = !rows.length;
    all.querySelector('label').textContent = rows.length === 1 ? 'Selecionar o da lista' : `Selecionar os ${rows.length} da lista`;
    const { size } = state.selected;
    const hidden = size - marked;
    const unselect = (...gone) => () => { for (const n of gone) state.selected.delete(n); updateCount(); list.draw(); if (!state.selected.size) box.focus(); };
    keepFocus(selection, () => selection.replaceChildren(
      h('div', { class: 'app-actions' }, h('strong', { role: 'status' }, size === 1 ? '1 selecionado' : `${size} selecionados`),
        hidden > 0 && h('span', { class: 'app-subtle' }, hidden === 1 ? '1 deles não aparece com este filtro' : `${hidden} deles não aparecem com este filtro`),
        button('Limpar seleção', { variant: 'link', small: true, onclick: unselect(...state.selected) })),
      h('ul', { class: 'app-labels', role: 'list' }, [...state.selected].sort().map((n) => h('li', {}, removable(n, `Retirar ${n} da seleção`, unselect(n)))))));
    selection.hidden = !size;
    if (monitoring) monitor.querySelector('.pf-v6-c-button__text').textContent = allMonitored() ? 'Desativar monitoramento' : 'Ativar monitoramento';
  };
  const list = table({
    label: 'Namespaces',
    columns: [{ title: '', hidden: 'Seleção', narrow: true }, { title: 'Nome', sort: (n) => n.name }, { title: 'Tipo', sort: (n) => (n.system ? 1 : 0) },
      ...(monitoring ? [{ title: 'Monitoramento', sort: (n) => (n.logging.enabled ? 0 : 1) }] : []), 'Perfis'],
    items: shownNow,
    empty: () => (filters.type === 'all' ? 'Nenhum namespace com este nome.' : `Nenhum namespace ${filters.type === 'app' ? 'de aplicação' : 'da plataforma'} com este nome. Mude o tipo para Todos para procurar nos outros.`),
    row: (n) => [
      check('', { 'aria-label': `Selecionar ${n.name}`, checked: state.selected.has(n.name), onchange: (e) => { state.selected[e.target.checked ? 'add' : 'delete'](n.name); updateCount(); } }),
      resource('NS', n.name),
      n.system ? 'Plataforma' : 'Aplicação',
      ...(monitoring ? [n.logging.enabled ? label('success', 'Ativo') : none('Inativo')] : []),
      byNs[n.name]?.map((s) => h('div', { class: 'app-labels' }, link(s.profile, 'profiles', s.profile), stateLabel(s.state, STATES[s.state][1]), s.message && h('span', { class: 'app-subtle' }, s.message))) ?? none(),
    ],
  });
  updateCount();
  const filtered = () => { list.draw(); updateCount(); };
  const select = h('select', { 'aria-label': 'Perfil' }, state.profiles.map((p) => h('option', {}, p.metadata.name)));
  const assign = (add) => async () => {
    const names = [...state.selected];
    if (!names.length || !select.value) throw new Error('Selecione ao menos um namespace e um perfil.');
    const p = state.profiles.find((x) => x.metadata.name === select.value);
    const path = `profiles/${encodeURIComponent(p.metadata.name)}/namespaces`;
    const body = add ? { add: names, allowSystem: true } : { remove: names };
    const impact = await api('POST', `${path}?dryRun=true`, body);
    if (impact.unchanged) throw new Error(`Nada a mudar: ${names.join(', ')} ${add ? 'já' : 'não'} ${names.length > 1 ? 'estão' : 'está'} na lista do perfil ${p.metadata.name}.`);
    const save = async () => {
      await api('POST', path, { ...body, generation: impact.generation });
      state.selected.clear();
      await new Promise((r) => setTimeout(r, 1200)); // tempo para o operador publicar o status
      go('namespaces');
      notice(p.spec.mode === 'DryRun' ? `${count(names.length)} ${add ? 'na lista' : 'fora da lista'} do perfil ${p.metadata.name}, que está em simulação.${keptText(impact)}`
        : `Perfil ${p.metadata.name} ${add ? 'aplicado em' : 'retirado de'} ${count(names.length)}.`);
    };
    const system = names.filter((n) => state.cluster.namespaces.find((x) => x.name === n)?.system);
    await confirmImpact(add ? `Aplicar o perfil ${p.metadata.name}?` : `Retirar o perfil ${p.metadata.name}?`, add ? 'Aplicar' : 'Retirar', impact, save,
      add && system.length ? [h('p', {}, `${system.join(', ')}: ao confirmar, ${system.length > 1 ? 'entram' : 'entra'} também na lista de namespaces de sistema liberados do perfil. Teste antes com o perfil em modo de simulação.`)] : []);
  };
  return page({ title: 'Namespaces', description: `Selecione namespaces para incluir na lista de um perfil ou retirar dela. Isso não altera os namespaces.${monitoring ? ' O monitoramento registra o que as policies bloqueiam e muda só uma anotação deles.' : ''}` },
    toolbar(search('Filtrar por nome', (v) => { filters.namespaces = v; filtered(); }, filters.namespaces), typeFilter('type', filtered)),
    toolbar(control(select), button('Aplicar perfil', { variant: 'primary', onclick: run(assign(true)) }), button('Retirar perfil', { onclick: run(assign(false)) }), monitoring && monitor),
    all, selection, list);
}

function viewPolicies(ns, name) {
  const origin = (p) => (p.profile ? label('success', `Perfil ${p.profile}`) : label('', 'Criada fora do operador'));
  if (ns) {
    const p = state.policies.find((x) => x.namespace === ns && x.name === name);
    if (!p) return notFound(name ?? ns, 'policies');
    return page({ title: p.name, badge: 'NP', breadcrumb: [['Policies em uso', 'policies']] },
      card('Detalhes', {}, details([
        ['Namespace', resource('NS', p.namespace)],
        ['Origem', p.profile && admin() ? resource('NPP', link(p.profile, 'profiles', p.profile)) : origin(p)],
      ])),
      card('YAML', {}, yamlView(p.yaml)));
  }
  const list = table({
    label: 'NetworkPolicies',
    columns: [{ title: 'Nome', sort: (p) => p.name }, { title: 'Namespace', sort: (p) => p.namespace }, { title: 'Origem', sort: (p) => p.profile ?? '' }],
    items: () => state.policies.filter((p) => `${p.namespace}/${p.name}`.toLowerCase().includes(filters.policies) && ofType('policiesType', p.system)),
    row: (p) => [resource('NP', link(p.name, 'policies', p.namespace, p.name)), resource('NS', p.namespace), origin(p)],
    empty: () => (!state.policies.length ? 'Nenhuma NetworkPolicy nos namespaces a que você tem acesso.'
      : filters.policiesType === 'all' ? 'Nenhuma NetworkPolicy com este filtro.' : 'Nenhuma NetworkPolicy com estes filtros. Mude o tipo para Todos para procurar nas outras.'),
  });
  return page({ title: 'Policies em uso', description: 'As NetworkPolicies dos namespaces a que você tem acesso, criadas ou não pelo operador.' },
    toolbar(search('Filtrar por namespace ou nome', (v) => { filters.policies = v; list.draw(); }, filters.policies), typeFilter('policiesType', () => list.draw())), list);
}

function viewCluster() {
  const f = state.cluster.facts;
  const show = (l) => (l?.length ? l.join(', ') : '—');
  const services = table({
    label: 'Services',
    columns: [{ title: 'Nome', sort: (s) => s.name }, { title: 'Namespace', sort: (s) => s.namespace }, 'ClusterIP', 'Endpoints', 'Portas do pod', 'Endereço externo'],
    items: () => state.cluster.services.filter((s) => `${s.namespace}/${s.name}`.includes(filters.services)),
    row: (s) => [resource('S', s.name), resource('NS', s.namespace), show(s.clusterIPs), show(s.endpoints), show(s.ports), show(s.externalIPs)],
  });
  return page({ title: 'Endereços e Services', description: 'O que o operador descobriu neste cluster e usa para calcular os IPs das policies.' },
    f.warnings.length > 0 && alert('warning', 'Avisos da descoberta', f.warnings.map((w) => h('p', {}, w))),
    card('Endereços descobertos', {}, details([
      ['Rede', f.networkType || '—'], ['Pods', show(f.podNetworks)], ['Services', show(f.serviceNetworks)], ['Nós (machineNetwork)', show(f.machineNetworks)],
      ['API: endpoints', show(f.apiEndpoints)], ['API: VIP', show(f.apiVIPs)], ['API: nome resolve para', show(f.apiResolved)],
      ['Rotas: VIP', show(f.ingressVIPs)], ['Rotas: nome resolve para', show(f.appsResolved)], ['Publicação do router', f.routerPublish || '—'],
    ])),
    card('Nós', {}, table({ label: 'Nós', columns: [{ title: 'Nome', sort: (n) => n.name }, 'IPs', 'Papéis'], items: () => f.nodes, row: (n) => [resource('N', n.name), show([...n.ips, ...(n.externalIPs ?? [])]), show(n.roles)] })),
    card('Services', {}, toolbar(search('Filtrar por namespace ou nome', (v) => { filters.services = v; services.draw(); }, filters.services)), services));
}

// ---------------------------------------------------------------- editor

// O servidor recusa campos desconhecidos; o status não volta.
const payload = () => {
  const { metadata: m, spec } = state.edit;
  return { metadata: { name: m.name, ...(m.resourceVersion && { resourceVersion: m.resourceVersion }) }, spec };
};
const splitList = (text) => [...new Set(text.split(',').map((s) => s.trim()).filter(Boolean))];

let previewSeq = 0;
let previewTimer;
// draft diz que o perfil veio da descoberta e ainda não foi gravado, então sair do editor o perde.
function viewEditor(existing, draft = false) {
  state.edit = existing ? structuredClone(existing) : { metadata: { name: '' }, spec: { mode: 'DryRun', policies: [newPolicy.ingress(), newPolicy.egress()] } };
  state.editView = 'profile';
  state.saved = draft ? '' : snapshot();
  return drawEditor();
}
const snapshot = () => JSON.stringify(sortKeys(payload()));
const unsaved = () => state.edit !== null && snapshot() !== state.saved;
const redraw = () => keepFocus($('main'), () => { const y = $('main').scrollTop; $('main').replaceChildren(...drawEditor()); $('main').scrollTop = y; });

function drawEditor() {
  const p = state.edit;
  const { spec } = p;
  const isNew = !p.metadata.resourceVersion;
  const out = yamlView();
  const refresh = async () => {
    const seq = ++previewSeq;
    let text;
    try { text = (await api('POST', state.editView === 'profile' ? 'yaml/render' : 'preview', payload())).yaml; } catch (e) { text = e.message; }
    if (seq === previewSeq) out.show(text);
  };
  const changed = () => { clearTimeout(previewTimer); previewTimer = setTimeout(refresh, 250); };
  refresh();

  const text = (obj, key, props = {}) => h('input', { value: obj[key] ?? '', ...props, oninput: (e) => { obj[key] = e.target.value.trim() || undefined; changed(); } });
  const listField = (key, props) => h('input', {
    value: (spec[key] ?? []).join(', '), ...props,
    oninput: (e) => { const l = splitList(e.target.value); spec[key] = l.length ? l : undefined; changed(); },
  });
  const general = card('Perfil', {}, form(
    columns(
      field('Nome', text(p.metadata, 'name', { disabled: !isNew, required: isNew, placeholder: 'isolamento-padrao' })),
      field('Modo', h('select', { onchange: (e) => { spec.mode = e.target.value; changed(); } },
        [['DryRun', 'Simulação: só relata'], ['Enforce', 'Aplicar nos namespaces']].map(([v, t]) => h('option', { value: v, selected: (spec.mode || 'Enforce') === v }, t))))),
    field('Descrição', h('input', { value: spec.description ?? '', oninput: (e) => { spec.description = e.target.value || undefined; changed(); } })),
    field('Namespaces', listField('namespaces', { placeholder: 'loja-web, financeiro-*' }), 'Nomes separados por vírgula. O * vale em qualquer posição, como app-*-xyz. Os namespaces não são alterados.'),
    field('Namespaces de sistema liberados', listField('allowedSystemNamespaces', { placeholder: 'nenhum' }), 'Um openshift-* ou kube-* só recebe policies se estiver nas duas listas.'),
    check('Ativar também por anotação no namespace', { checked: !!spec.annotation, onchange: (e) => { spec.annotation = e.target.checked ? {} : undefined; redraw(); } }),
    spec.annotation && columns(
      field('Chave da anotação', text(spec.annotation, 'key', { placeholder: DEFAULT_KEY })),
      field('Valor da anotação', text(spec.annotation, 'value', { placeholder: 'o nome do perfil' })))));
  const addPolicy = (kind) => {
    const n = newPolicy[kind]();
    for (let base = n.name, c = 2; spec.policies.some((x) => x.name === n.name); c++) n.name = `${base}-${c}`;
    spec.policies.push(n); redraw();
  };

  const save = async (dry) => {
    if (!p.metadata.name) throw new Error('Dê um nome ao perfil.');
    const path = `profiles/${encodeURIComponent(p.metadata.name)}`;
    const body = payload(); // o que a pessoa conferiu é o que vai ser gravado
    await api('PUT', `${path}?dryRun=true`, body);
    if (dry) { notice('Perfil válido: a API do cluster aceitou todas as policies. Nada foi gravado.'); return; }
    const impact = await api('POST', 'impact', body);
    await confirmImpact(`Salvar o perfil ${p.metadata.name} e aplicar as mudanças?`, isNew ? 'Criar e aplicar' : 'Salvar e aplicar', impact, async () => {
      const saved = await api('PUT', path, body);
      state.saved = snapshot();
      await new Promise((r) => setTimeout(r, 1000)); // tempo para o operador publicar o status
      go('profiles', saved.metadata.name);
      notice(`Perfil ${saved.metadata.name} salvo.${keptText(impact)}`);
    });
  };
  const noDNS = spec.policies.some((x) => x.spec.policyTypes?.includes('Egress'))
    && !spec.policies.some((x) => (x.spec.egress ?? []).some((r) => !r.ports || r.ports.some((q) => [53, 5353].includes(q.port))));
  return page({ title: isNew ? 'Criar perfil' : `Editar ${p.metadata.name}`, badge: isNew ? undefined : 'NPP', breadcrumb: [['Perfis', 'profiles'], ...(isNew ? [] : [[p.metadata.name, 'profiles', p.metadata.name]])] },
    noDNS && alert('warning', 'Este perfil restringe a saída e não libera DNS', 'As aplicações deixariam de resolver nomes.'),
    h('div', { class: 'app-editor' },
      h('div', { class: 'app-stack' }, general, spec.policies.map((pol, i) => policyCard(pol, i, changed)),
        h('div', { class: 'app-actions' }, h('span', {}, 'Adicionar policy:'),
          [['ingress', 'Isolar entrada'], ['egress', 'Isolar saída'], ['empty', 'Vazia']].map(([k, t]) => button(t, { small: true, onclick: () => addPolicy(k) })))),
      h('aside', {}, card('Resultado em YAML', { actions: button('Editar YAML', { variant: 'link', small: true, onclick: run(editYAML) }) },
        tabs('Resultado', [['profile', 'Perfil'], ['preview', 'Policies neste cluster']], state.editView, (k) => { state.editView = k; redraw(); }), out))),
    footer(button(isNew ? 'Criar' : 'Salvar', { variant: 'primary', onclick: run(() => save(false)) }),
      button('Validar', { onclick: run(() => save(true)) }), button('Cancelar', { variant: 'link', onclick: () => { notice(''); go('profiles', ...(isNew ? [] : [p.metadata.name])); } })));
}

async function editYAML() {
  const { yaml } = await api('POST', 'yaml/render', payload());
  const area = h('textarea', { class: 'app-code', value: yaml, spellcheck: false, 'aria-label': 'YAML do perfil' });
  dialog('YAML do perfil', control(area), 'Usar este YAML', async () => {
    const parsed = await api('POST', 'yaml/parse', { yaml: area.value });
    const { resourceVersion, name } = state.edit.metadata;
    if (resourceVersion && parsed.metadata.name !== name) throw new Error('O nome de um perfil existente não pode mudar.');
    state.edit = { metadata: { name: parsed.metadata.name ?? '', resourceVersion }, spec: { ...parsed.spec, policies: parsed.spec.policies ?? [] } };
    redraw();
  }, { wide: true });
}

function policyCard(pol, index, changed) {
  const { spec } = pol;
  const has = (t) => spec.policyTypes?.includes(t);
  const toggle = (t, key) => (e) => {
    const on = e.target.checked;
    spec.policyTypes = ['Ingress', 'Egress'].filter((x) => (x === t ? on : has(x)));
    if (!on) { delete spec[key]; if (t === 'Egress') delete pol.clusterEgress; }
    redraw();
  };
  const sel = spec.podSelector ?? {};
  const row = (title, detail, remove, extra) => h('li', {}, h('div', {}, title ? [h('strong', {}, title), h('div', { class: 'app-subtle' }, detail)] : detail, extra),
    button('', { variant: 'plain', icon: 'close', 'aria-label': `Remover ${title ?? detail}`, onclick: () => { remove(); redraw(); } }));
  const rules = (key, dir) => (spec[key] ?? []).map((r, i) => { const t = ruleText(r, dir); return row(t.title, t.text, () => spec[key].splice(i, 1)); });
  const push = (key, rule) => { (spec[key] ??= []).push(rule); redraw(); };
  const adder = (text, groups) => control(h('select', {
    'aria-label': text,
    onchange: (e) => { const fn = groups[+e.target.value]?.[1]; e.target.value = ''; fn?.(); },
  }, h('option', { value: '' }, text), groups.map(([t], i) => h('option', { value: String(i) }, t))));

  const clusterRows = (pol.clusterEgress ?? []).map((c, i) => row(CLUSTER_EGRESS[c.type][0], CLUSTER_EGRESS[c.type][1], () => { pol.clusterEgress.splice(i, 1); }, h('div', {},
    c.type === 'ExternalNetworks' && check('Bloquear só os IPs dos nós (há bancos ou serviços na mesma rede)', { checked: c.nodeMatch === 'Individual', onchange: (e) => { c.nodeMatch = e.target.checked ? 'Individual' : 'MachineNetwork'; changed(); } }),
    control(h('input', {
      'aria-label': 'IPs adicionais', value: (c.additionalCIDRs ?? []).join(', '),
      placeholder: c.type === 'ExternalNetworks' ? 'IPs a bloquear também' : 'IPs a liberar também',
      oninput: (e) => { const l = splitList(e.target.value); c.additionalCIDRs = l.length ? l : undefined; changed(); },
    })))));
  const missing = Object.keys(CLUSTER_EGRESS).filter((t) => !(pol.clusterEgress ?? []).some((c) => c.type === t));
  const list = (title, rows, blocked, add) => h('div', { class: 'app-stack' }, h('h3', { class: 'pf-v6-c-title pf-m-md' }, title),
    rows.length ? h('ul', { class: 'app-rules' }, rows) : h('p', { class: 'app-subtle' }, blocked), add);

  return card(`Policy ${index + 1}`, { actions: button('Remover policy', { variant: 'link', small: true, class: 'pf-m-danger', onclick: () => { state.edit.spec.policies.splice(index, 1); redraw(); } }) },
    form(
      columns(
        field('Nome da policy', h('input', { value: pol.name, required: true, oninput: (e) => { pol.name = e.target.value.trim(); changed(); } })),
        sel.matchExpressions?.length
          ? field('Pods atingidos', h('input', { value: labelsText(sel), disabled: true }), 'Usa matchExpressions; edite pelo YAML.')
          : field('Pods atingidos', h('input', {
            value: labelsText(sel), placeholder: 'todos os pods do namespace',
            onchange: (e) => { try { const l = parseLabels(e.target.value); spec.podSelector = Object.keys(l).length ? { matchLabels: l } : {}; notice(''); changed(); } catch (err) { notice(err.message, true); } },
          }), 'Labels chave=valor, separados por vírgula.')),
      h('div', { class: 'app-actions' }, 'Controla:', check('Entrada', { checked: has('Ingress'), onchange: toggle('Ingress', 'ingress') }), check('Saída', { checked: has('Egress'), onchange: toggle('Egress', 'egress') }))),
    has('Ingress') && list('Entrada permitida', rules('ingress', 'from'), 'Nenhuma: toda entrada fica bloqueada.', adder('Permitir entrada de…', [
      ...Object.values(INGRESS).map(([t, make]) => [t, () => push('ingress', make())]),
      ['Outro namespace…', () => askNamespace('from', (r) => push('ingress', r))],
      ['IP ou rede…', () => askCIDR('from', (r) => push('ingress', r))],
    ])),
    has('Egress') && list('Saída permitida', [...rules('egress', 'to'), ...clusterRows], 'Nenhuma: toda saída fica bloqueada.', adder('Permitir saída para…', [
      ...Object.values(EGRESS).map(([t, make]) => [t, () => push('egress', make())]),
      ['Service do cluster…', () => askService((r) => push('egress', r))],
      ['Outro namespace…', () => askNamespace('to', (r) => push('egress', r))],
      ['IP ou rede…', () => askCIDR('to', (r) => push('egress', r))],
      ...missing.map((t) => [CLUSTER_EGRESS[t][0], () => { (pol.clusterEgress ??= []).push({ type: t }); redraw(); }]),
    ])));
}

const PORT_HELP = 'Porta do pod, não a do Service. Exemplos: 8080, 53/UDP, 8000-8100. Vazio libera todas.';
const withPorts = (rule, text) => { const ports = parsePorts(text); return ports.length ? { ...rule, ports } : rule; };

function askNamespace(dir, done) {
  const ns = h('input', { required: true, list: 'ns-list' });
  const pods = h('input', { placeholder: 'todos' });
  const ports = h('input', { placeholder: 'todas' });
  dialog(dir === 'from' ? 'Permitir entrada de um namespace' : 'Permitir saída para um namespace', [
    datalist('ns-list', state.cluster.namespaces.map((n) => n.name)),
    form(field('Namespace', ns), field('Labels dos pods', pods, 'chave=valor, separados por vírgula'), field('Portas', ports, PORT_HELP)),
  ], 'Adicionar', () => {
    const labels = parseLabels(pods.value);
    done(withPorts({ [dir]: [{ namespaceSelector: nsSel(ns.value.trim()), ...(Object.keys(labels).length && { podSelector: { matchLabels: labels } }) }] }, ports.value));
  });
}
function askCIDR(dir, done) {
  const ip = h('input', { required: true, placeholder: '10.20.30.40 ou 10.20.0.0/16', list: 'ip-list' });
  const ports = h('input', { placeholder: 'todas' });
  dialog(dir === 'from' ? 'Permitir entrada de IPs' : 'Permitir saída para IPs', [
    datalist('ip-list', state.cluster.facts.nodes.flatMap((n) => n.ips)),
    form(field('IPs ou redes', ip, 'Separe por vírgula. Para destinos dentro do cluster, use Service ou namespace: o ClusterIP não funciona aqui.'), field('Portas', ports, PORT_HELP)),
  ], 'Adicionar', () => {
    const list = ip.value.split(',').map((s) => s.trim()).filter(Boolean);
    if (!list.length) throw new Error('Informe ao menos um IP.'); // sem destino, a regra liberaria tudo
    const svc = state.cluster.services.find((s) => (s.clusterIPs ?? []).some((c) => list.includes(c)));
    if (svc) throw new Error(`Este é o ClusterIP do Service ${svc.namespace}/${svc.name}, e liberá-lo não tem efeito. Use "Service do cluster".`);
    done(withPorts({ [dir]: list.map((s) => ({ ipBlock: { cidr: s.includes('/') ? s : `${s}/${s.includes(':') ? 128 : 32}` } })) }, ports.value));
  });
}
function askService(done) {
  const input = h('input', { required: true, list: 'svc-list', placeholder: 'namespace/nome' });
  const info = h('div', { class: 'app-stack' });
  const find = () => state.cluster.services.find((s) => `${s.namespace}/${s.name}` === input.value.trim());
  input.addEventListener('input', () => {
    const s = find();
    info.replaceChildren(...(s ? [
      s.egress && h('p', { class: 'app-subtle' }, ruleText(s.egress, 'to').text), s.note && alert('info', s.note),
      s.egress?.ports?.length > 1 && h('div', { class: 'app-actions' }, 'Portas:', s.egress.ports.map((p, i) => check(`${p.port}/${p.protocol}`, { checked: true, value: String(i), name: 'port' }))),
    ].filter(Boolean) : []));
  });
  dialog('Permitir saída para um Service', [datalist('svc-list', state.cluster.services.map((s) => `${s.namespace}/${s.name}`)), form(field('Service', input)), info], 'Adicionar', () => {
    const s = find();
    if (!s) throw new Error('Service não encontrado.');
    if (!s.egress) throw new Error(s.note);
    const rule = structuredClone(s.egress);
    const boxes = [...info.querySelectorAll('[name=port]')];
    if (boxes.length) rule.ports = rule.ports.filter((_, i) => boxes[i].checked);
    if (boxes.length && !rule.ports.length) throw new Error('Marque ao menos uma porta.');
    done(rule);
  });
}

// ---------------------------------------------------------------- início

$('nav-toggle').addEventListener('click', () => {
  // Em tela larga o menu começa aberto; em tela estreita, fechado.
  $('sidebar').classList.toggle(matchMedia('(min-width: 75rem)').matches ? 'pf-m-collapsed' : 'pf-m-expanded');
});
$('skip').addEventListener('click', (e) => { e.preventDefault(); $('main').focus(); });

// Com alterações não salvas, sair do editor pede confirmação. O endereço volta ao do editor até a resposta.
let current = location.hash;
addEventListener('hashchange', run(async () => {
  const target = location.hash;
  if (target !== current && unsaved()) {
    history.replaceState(null, '', current || '#/');
    dialog('Sair sem salvar?', h('p', {}, 'As alterações deste perfil serão perdidas.'), 'Sair sem salvar', async () => {
      state.edit = null;
      location.hash = target;
    }, { danger: true, cancel: 'Continuar editando' });
    return;
  }
  current = target;
  await open();
}));
addEventListener('beforeunload', (e) => { if (unsaved()) e.preventDefault(); });

async function start() {
  try {
    state.me = await api('GET', 'me');
  } catch (e) {
    $('main').replaceChildren(errorState(e, run(start)));
    return;
  }
  $('user').textContent = `${state.me.user}${state.me.admin ? '' : ' (somente leitura)'}`;
  await open();
}
run(start)();
