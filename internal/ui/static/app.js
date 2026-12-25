// Interface do netpol-operator. Sem dependências nem etapa de build.
const $ = (id) => document.getElementById(id);

// h cria elementos; textos sempre entram como texto, nunca como HTML.
function h(tag, props = {}, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (v === undefined || v === false || v === null) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k === 'class') el.className = v;
    else if (k in el && k !== 'list') el[k] = v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  el.append(...children.flat(Infinity).filter((c) => c !== undefined && c !== null && c !== false));
  return el;
}

async function api(method, path, body) {
  const res = await fetch(`api/${path}`, {
    method,
    headers: { 'X-Netpol-Ui': '1', ...(body && { 'Content-Type': 'application/json' }) },
    body: body && JSON.stringify(body),
  });
  const data = await res.json().catch(() => ({ error: `Resposta inesperada do servidor (HTTP ${res.status}). Recarregue a página.` }));
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

function notice(text, bad = false) { $('notice').textContent = text; $('notice').className = bad ? 'bad' : ''; }
// run executa uma ação do usuário com o botão travado e mostra a falha.
const run = (fn) => async (ev) => {
  const btn = ev?.currentTarget;
  if (btn) btn.disabled = true;
  try { await fn(ev); } catch (e) { notice(e.message, true); } finally { if (btn) btn.disabled = false; }
};

const state = { me: null, tab: 'profiles', cluster: null, profiles: [], policies: [], selected: new Set(), filter: '', edit: null };
const DEFAULT_KEY = 'netpol.luizfao.github.io/profile';
const NS_LABEL = 'kubernetes.io/metadata.name';
const STATES = {
  Applied: ['ok', 'aplicado'], DryRun: ['', 'simulação'], Blocked: ['warn', 'bloqueado'],
  NotFound: ['', 'não existe'], Conflict: ['bad', 'conflito'], Error: ['bad', 'erro'],
};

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
  ExternalNetworks: ['Redes externas', 'Tudo fora do cluster. Bloqueia pods, Services, nós e API; o operador calcula os IPs.'],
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

const TABS = { profiles: ['Perfis', viewProfiles], namespaces: ['Namespaces', viewNamespaces], policies: ['Policies em uso', viewPolicies], cluster: ['Cluster', viewCluster] };
const visibleTabs = () => (state.me.admin ? Object.keys(TABS) : ['policies']);

async function load() {
  if (state.me.admin) {
    [state.cluster, state.profiles, state.policies] = await Promise.all([api('GET', 'cluster'), api('GET', 'profiles'), api('GET', 'policies')]);
  } else state.policies = await api('GET', 'policies');
}
function render() {
  $('tabs').replaceChildren(...visibleTabs().map((t) => h('button', {
    'aria-current': state.tab === t && 'page',
    onclick: run(async () => { state.tab = t; state.edit = null; state.filter = ''; notice(''); await load(); render(); }),
  }, TABS[t][0])));
  $('main').replaceChildren(...[state.edit ? viewEditor() : TABS[state.tab][1]()].flat());
}

function dialog(title, body, action, fn, danger = false) {
  const d = $('dialog');
  const error = h('p', { class: 'small', role: 'alert' });
  d.replaceChildren(h('h2', {}, title), h('form', {
    onsubmit: async (ev) => {
      ev.preventDefault();
      const ok = ev.submitter;
      ok.disabled = true;
      try { await fn(); d.close(); } catch (e) { error.textContent = e.message; } finally { ok.disabled = false; }
    },
  }, body, error, h('div', { class: 'end' },
    h('button', { type: 'button', onclick: () => d.close() }, 'Cancelar'),
    h('button', { class: danger ? 'danger' : 'primary' }, action))));
  d.showModal();
}
const field = (label, input, help) => h('label', { class: 'field' }, h('span', {}, label), input, help && h('small', {}, help));
const chip = (st, text, title) => h('span', { class: `chip ${STATES[st]?.[0] ?? ''}`, title }, text);

function viewProfiles() {
  const rows = state.profiles.map((p) => {
    const ns = p.status?.namespaces ?? [];
    const count = Object.groupBy(ns, (n) => n.state);
    return h('tr', {},
      h('td', {}, h('button', { class: 'plain', onclick: run(() => openEditor(p)) }, h('strong', {}, p.metadata.name)), h('div', { class: 'muted small' }, p.spec.description)),
      h('td', {}, p.spec.namespaces?.join(', '), p.spec.annotation && h('div', { class: 'small muted' }, 'anotação ', h('code', {}, `${p.spec.annotation.key || DEFAULT_KEY}=${p.spec.annotation.value || p.metadata.name}`)), !p.spec.namespaces?.length && !p.spec.annotation && h('span', { class: 'muted' }, 'nenhum')),
      h('td', {}, String(p.spec.policies.length)),
      h('td', {}, ns.length ? Object.entries(count).map(([s, l]) => chip(s, `${l.length} ${STATES[s][1]}`, l.map((n) => `${n.name}${n.message ? `: ${n.message}` : ''}`).join('\n'))) : h('span', { class: 'muted' }, 'nenhum')),
      h('td', {}, h('button', { class: 'plain danger', 'aria-label': `Excluir ${p.metadata.name}`, onclick: () => confirmDelete(p) }, 'Excluir')));
  });
  return [
    h('div', { class: 'bar' }, h('h1', { class: 'grow' }, 'Perfis'), h('button', { class: 'primary', onclick: run(() => openEditor()) }, 'Novo perfil')),
    rows.length
      ? h('div', { class: 'panel scroll' }, h('table', {}, h('thead', {}, h('tr', {}, ['Perfil', 'Vale para', 'Policies', 'Situação', ''].map((t) => h('th', {}, t)))), h('tbody', {}, rows)))
      : h('div', { class: 'panel' }, h('p', {}, 'Nenhum perfil ainda.'), h('p', { class: 'muted' }, 'Um perfil reúne NetworkPolicies e vale para os namespaces que você listar nele.')),
  ];
}
function confirmDelete(p) {
  const n = p.status?.appliedNamespaces ?? 0;
  dialog(`Excluir o perfil ${p.metadata.name}?`,
    h('p', {}, n ? `As policies dele serão removidas de ${n} namespace(s), que ficam sem essas restrições de rede.` : 'Ele não está aplicado em nenhum namespace.'),
    'Excluir', async () => { await api('DELETE', `profiles/${encodeURIComponent(p.metadata.name)}`); await load(); notice(`Perfil ${p.metadata.name} excluído.`); render(); }, true);
}

function filterInput(redraw, label) {
  return h('input', { type: 'search', placeholder: label, 'aria-label': label, value: state.filter, oninput: (e) => { state.filter = e.target.value.toLowerCase(); redraw(); } });
}

function viewNamespaces() {
  const byNs = {};
  for (const p of state.profiles) for (const n of p.status?.namespaces ?? []) (byNs[n.name] ??= []).push({ ...n, profile: p.metadata.name });
  const body = h('tbody');
  const count = h('span', { class: 'muted small' });
  const updateCount = () => { count.textContent = `${state.selected.size} selecionado(s)`; };
  const draw = () => body.replaceChildren(...state.cluster.namespaces.filter((n) => n.name.includes(state.filter)).map((n) => {
    return h('tr', {},
      h('td', {}, h('input', { type: 'checkbox', 'aria-label': `Selecionar ${n.name}`, checked: state.selected.has(n.name), onchange: (e) => { state.selected[e.target.checked ? 'add' : 'delete'](n.name); updateCount(); } })),
      h('td', {}, n.name, ' ', n.system && h('span', { class: 'chip' }, 'sistema')),
      h('td', {},
        (byNs[n.name] ?? []).map((s) => h('div', {}, chip(s.state, `${s.profile}: ${STATES[s.state][1]}`), h('span', { class: 'muted small' }, s.message ?? '')))));
  }));
  draw(); updateCount();
  const select = h('select', { 'aria-label': 'Perfil' }, state.profiles.map((p) => h('option', {}, p.metadata.name)));
  const assign = (add) => async () => {
    const names = [...state.selected];
    if (!names.length || !select.value) throw new Error('Selecione ao menos um namespace e um perfil.');
    const p = state.profiles.find((x) => x.metadata.name === select.value);
    const go = async () => {
      await api('POST', `profiles/${encodeURIComponent(p.metadata.name)}/namespaces`, add ? { add: names, allowSystem: true } : { remove: names });
      state.selected.clear();
      await new Promise((r) => setTimeout(r, 1200)); // tempo para o operador publicar o status
      await load();
      notice(`Perfil ${p.metadata.name} ${add ? 'passa a valer em' : 'deixa de valer em'} ${names.length} namespace(s).`);
      render();
    };
    const system = names.filter((n) => state.cluster.namespaces.find((x) => x.name === n)?.system);
    if (add && system.length) {
      dialog('Aplicar em namespaces de sistema?', [
        h('p', {}, `${system.join(', ')} ${system.length > 1 ? 'fazem' : 'faz'} parte da plataforma. Uma policy errada ali pode afetar o cluster inteiro.`),
        h('p', {}, 'Ao confirmar, eles entram também na lista de namespaces de sistema liberados do perfil. Teste antes com o perfil em modo de simulação.'),
      ], 'Aplicar', go, true);
    } else await go();
  };
  return [
    h('div', { class: 'bar' }, h('h1', { class: 'grow' }, 'Namespaces'), filterInput(draw, 'Filtrar namespaces')),
    h('div', { class: 'bar' }, count, select, h('button', { class: 'primary', onclick: run(assign(true)) }, 'Aplicar perfil'), h('button', { onclick: run(assign(false)) }, 'Retirar perfil')),
    h('div', { class: 'panel scroll' }, h('table', {}, h('thead', {}, h('tr', {}, ['', 'Namespace', 'Perfis'].map((t) => h('th', {}, t)))), body)),
  ];
}

function viewPolicies() {
  const box = h('div');
  const draw = () => {
    const list = state.policies.filter((p) => `${p.namespace}/${p.name}`.toLowerCase().includes(state.filter));
    box.replaceChildren(...(list.length ? list.map((p) => h('details', { class: 'panel' },
      h('summary', {}, h('strong', {}, p.namespace), ` / ${p.name} `, h('span', { class: `chip ${p.profile ? 'ok' : ''}` }, p.profile ? `perfil ${p.profile}` : 'criada fora do operador')),
      h('pre', { tabIndex: 0 }, p.yaml))) : [h('p', { class: 'panel muted' }, 'Nenhuma NetworkPolicy nos namespaces a que você tem acesso.')]));
  };
  draw();
  return [h('div', { class: 'bar' }, h('h1', { class: 'grow' }, 'Policies em uso'), filterInput(draw, 'Filtrar por namespace ou nome')), box];
}

function viewCluster() {
  const f = state.cluster.facts;
  const show = (l) => (l?.length ? l.join(', ') : '—');
  const body = h('tbody');
  const draw = () => body.replaceChildren(...state.cluster.services.filter((s) => `${s.namespace}/${s.name}`.includes(state.filter)).map((s) => h('tr', {},
    h('td', {}, `${s.namespace}/${s.name}`), h('td', {}, show(s.clusterIPs)), h('td', {}, show(s.endpoints)), h('td', {}, show(s.ports)), h('td', {}, show(s.externalIPs)))));
  draw();
  return [
    h('div', { class: 'bar' }, h('h1', {}, 'Cluster')),
    f.warnings.length > 0 && h('div', { class: 'panel' }, h('h2', {}, 'Avisos da descoberta'), f.warnings.map((w) => h('p', {}, w))),
    h('div', { class: 'panel' }, h('h2', {}, 'Endereços descobertos'), h('dl', {}, [
      ['Rede', f.networkType || '—'], ['Pods', show(f.podNetworks)], ['Services', show(f.serviceNetworks)], ['Nós (machineNetwork)', show(f.machineNetworks)],
      ['API: endpoints', show(f.apiEndpoints)], ['API: VIP', show(f.apiVIPs)], ['API: nome resolve para', show(f.apiResolved)],
      ['Rotas: VIP', show(f.ingressVIPs)], ['Rotas: nome resolve para', show(f.appsResolved)], ['Publicação do router', f.routerPublish || '—'],
    ].map(([k, v]) => [h('dt', {}, k), h('dd', {}, v)]))),
    h('div', { class: 'panel scroll' }, h('h2', {}, 'Nós'), h('table', {}, h('tbody', {}, f.nodes.map((n) => h('tr', {}, h('td', {}, n.name), h('td', {}, show(n.ips)), h('td', {}, show(n.roles))))))),
    h('div', { class: 'panel scroll' }, h('div', { class: 'bar' }, h('h2', { class: 'grow' }, 'Services'), filterInput(draw, 'Filtrar Services')),
      h('table', {}, h('thead', {}, h('tr', {}, ['Service', 'ClusterIP', 'Endpoints', 'Portas do pod', 'Endereço externo'].map((t) => h('th', {}, t)))), body)),
  ].filter(Boolean);
}

// ---------------------------------------------------------------- editor

function openEditor(p) {
  state.edit = p ? structuredClone(p) : {
    metadata: { name: '' },
    spec: { mode: 'DryRun', policies: [newPolicy.ingress(), newPolicy.egress()] },
  };
  state.editView = 'profile';
  notice('');
  render();
}
// O servidor recusa campos desconhecidos; o status não volta.
const payload = () => {
  const { metadata: m, spec } = state.edit;
  return { metadata: { name: m.name, ...(m.resourceVersion && { resourceVersion: m.resourceVersion }) }, spec };
};

let previewSeq = 0;
let previewTimer;
function viewEditor() {
  const p = state.edit;
  const { spec } = p;
  const isNew = !p.metadata.resourceVersion;
  const out = h('pre', { tabIndex: 0, 'aria-label': 'YAML' });
  const refresh = async () => {
    const seq = ++previewSeq;
    let text;
    try { text = (await api('POST', state.editView === 'profile' ? 'yaml/render' : 'preview', payload())).yaml; } catch (e) { text = e.message; }
    if (seq === previewSeq) out.textContent = text;
  };
  const changed = () => { clearTimeout(previewTimer); previewTimer = setTimeout(refresh, 250); };
  refresh();
  const redraw = () => { const y = scrollY; render(); scrollTo(0, y); };

  const text = (obj, key, props = {}) => h('input', { value: obj[key] ?? '', ...props, oninput: (e) => { obj[key] = e.target.value.trim() || undefined; changed(); } });
  const listField = (key, props) => h('input', {
    value: (spec[key] ?? []).join(', '), ...props,
    oninput: (e) => { const l = e.target.value.split(',').map((s) => s.trim()).filter(Boolean); spec[key] = l.length ? [...new Set(l)] : undefined; changed(); },
  });
  const form = h('section', {},
    h('div', { class: 'panel' },
      h('div', { class: 'two' },
        field('Nome', text(p.metadata, 'name', { disabled: !isNew, placeholder: 'isolamento-padrao' })),
        field('Modo', h('select', { onchange: (e) => { spec.mode = e.target.value; changed(); } },
          [['DryRun', 'Simulação: só relata'], ['Enforce', 'Aplicar nos namespaces']].map(([v, t]) => h('option', { value: v, selected: (spec.mode || 'Enforce') === v }, t))))),
      field('Descrição', h('input', { value: spec.description ?? '', oninput: (e) => { spec.description = e.target.value || undefined; changed(); } })),
      field('Namespaces', listField('namespaces', { placeholder: 'loja-web, financeiro-*' }), 'Nomes separados por vírgula. O * vale em qualquer posição, como app-*-xyz. Os namespaces não são alterados.'),
      field('Namespaces de sistema liberados', listField('allowedSystemNamespaces', { placeholder: 'nenhum' }), 'Um openshift-* ou kube-* só recebe policies se estiver nas duas listas.'),
      h('label', { class: 'check small' }, h('input', { type: 'checkbox', checked: !!spec.annotation, onchange: (e) => { spec.annotation = e.target.checked ? {} : undefined; redraw(); } }), 'Ativar também por anotação no namespace'),
      spec.annotation && h('div', { class: 'two' },
        field('Chave da anotação', text(spec.annotation, 'key', { placeholder: DEFAULT_KEY })),
        field('Valor da anotação', text(spec.annotation, 'value', { placeholder: 'o nome do perfil' })))),
    spec.policies.map((pol, i) => policyCard(pol, i, redraw, changed)),
    h('div', { class: 'bar' }, h('span', { class: 'muted' }, 'Adicionar policy:'),
      [['ingress', 'Isolar entrada'], ['egress', 'Isolar saída'], ['empty', 'Vazia']].map(([k, t]) => h('button', {
        onclick: () => {
          const n = newPolicy[k]();
          for (let base = n.name, c = 2; spec.policies.some((x) => x.name === n.name); c++) n.name = `${base}-${c}`;
          spec.policies.push(n); redraw();
        },
      }, t))));

  const save = async (dry) => {
    if (!p.metadata.name) throw new Error('Dê um nome ao perfil.');
    const saved = await api('PUT', `profiles/${encodeURIComponent(p.metadata.name)}${dry ? '?dryRun=true' : ''}`, payload());
    if (dry) return notice('Perfil válido: a API do cluster aceitou todas as policies. Nada foi gravado.');
    state.edit = null;
    await new Promise((r) => setTimeout(r, 1000));
    await load();
    render();
    notice(`Perfil ${saved.metadata.name} salvo.`);
  };
  const noDNS = spec.policies.some((x) => x.spec.policyTypes?.includes('Egress'))
    && !spec.policies.some((x) => (x.spec.egress ?? []).some((r) => !r.ports || r.ports.some((q) => [53, 5353].includes(q.port))));
  return [
    h('div', { class: 'bar' }, h('h1', { class: 'grow' }, isNew ? 'Novo perfil' : p.metadata.name),
      h('button', { onclick: () => { state.edit = null; notice(''); render(); } }, 'Voltar'),
      h('button', { onclick: run(() => save(true)) }, 'Validar'),
      h('button', { class: 'primary', onclick: run(() => save(false)) }, 'Salvar')),
    noDNS && h('p', { class: 'panel' }, 'Este perfil restringe a saída e não libera DNS. As aplicações deixariam de resolver nomes.'),
    h('div', { class: 'editor' }, form, h('aside', { class: 'panel' },
      h('div', { class: 'bar' },
        [['profile', 'Perfil'], ['preview', 'Policies neste cluster']].map(([k, t]) => h('button', { 'aria-pressed': String(state.editView === k), class: state.editView === k ? 'primary' : '', onclick: () => { state.editView = k; redraw(); } }, t)),
        h('span', { class: 'grow' }),
        h('button', { onclick: run(editYAML) }, 'Editar YAML')),
      out)),
  ].filter(Boolean);
}

async function editYAML() {
  const { yaml } = await api('POST', 'yaml/render', payload());
  const area = h('textarea', { class: 'code', value: yaml, spellcheck: false, 'aria-label': 'YAML do perfil' });
  dialog('YAML do perfil', area, 'Usar este YAML', async () => {
    const parsed = await api('POST', 'yaml/parse', { yaml: area.value });
    const { resourceVersion, name } = state.edit.metadata;
    if (resourceVersion && parsed.metadata.name !== name) throw new Error('O nome de um perfil existente não pode mudar.');
    state.edit = { metadata: { name: parsed.metadata.name ?? '', resourceVersion }, spec: { ...parsed.spec, policies: parsed.spec.policies ?? [] } };
    render();
  });
}

function policyCard(pol, index, redraw, changed) {
  const { spec } = pol;
  const has = (t) => spec.policyTypes?.includes(t);
  const toggle = (t, key) => (e) => {
    const on = e.target.checked;
    spec.policyTypes = ['Ingress', 'Egress'].filter((x) => (x === t ? on : has(x)));
    if (!on) { delete spec[key]; if (t === 'Egress') delete pol.clusterEgress; }
    redraw();
  };
  const sel = spec.podSelector ?? {};
  const row = (title, detail, remove, extra) => h('li', {}, h('div', {}, title && h('strong', {}, title), h('div', { class: 'muted small' }, detail), extra), h('button', { class: 'plain danger', 'aria-label': `Remover ${title ?? detail}`, onclick: () => { remove(); redraw(); } }, 'Remover'));
  const rules = (key, dir) => (spec[key] ?? []).map((r, i) => { const t = ruleText(r, dir); return row(t.title, t.text, () => spec[key].splice(i, 1)); });
  const push = (key, rule) => { (spec[key] ??= []).push(rule); redraw(); };
  const adder = (label, groups) => h('select', {
    'aria-label': label,
    onchange: (e) => { const fn = groups[+e.target.value]?.[1]; e.target.value = ''; fn?.(); },
  }, h('option', { value: '' }, label), groups.map(([t], i) => h('option', { value: String(i) }, t)));

  const clusterRows = (pol.clusterEgress ?? []).map((c, i) => row(CLUSTER_EGRESS[c.type][0], CLUSTER_EGRESS[c.type][1], () => { pol.clusterEgress.splice(i, 1); }, h('div', {},
    c.type === 'ExternalNetworks' && h('label', { class: 'check small' }, h('input', { type: 'checkbox', checked: c.nodeMatch === 'Individual', onchange: (e) => { c.nodeMatch = e.target.checked ? 'Individual' : 'MachineNetwork'; changed(); } }), 'Bloquear só os IPs dos nós (há bancos ou serviços na mesma rede)'),
    h('input', {
      class: 'small', 'aria-label': 'IPs adicionais', value: (c.additionalCIDRs ?? []).join(', '),
      placeholder: c.type === 'ExternalNetworks' ? 'IPs a bloquear também, como o IP público da API' : 'IPs a liberar também',
      oninput: (e) => { const l = e.target.value.split(',').map((s) => s.trim()).filter(Boolean); c.additionalCIDRs = l.length ? l : undefined; changed(); },
    }))));
  const missing = Object.keys(CLUSTER_EGRESS).filter((t) => !(pol.clusterEgress ?? []).some((c) => c.type === t));

  return h('div', { class: 'panel' },
    h('div', { class: 'bar' },
      h('input', { 'aria-label': 'Nome da policy', value: pol.name, oninput: (e) => { pol.name = e.target.value.trim(); changed(); } }),
      h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: has('Ingress'), onchange: toggle('Ingress', 'ingress') }), 'Entrada'),
      h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: has('Egress'), onchange: toggle('Egress', 'egress') }), 'Saída'),
      h('span', { class: 'grow' }),
      h('button', { class: 'plain danger', onclick: () => { state.edit.spec.policies.splice(index, 1); redraw(); } }, 'Remover policy')),
    sel.matchExpressions?.length
      ? h('p', { class: 'small' }, `Pods: ${labelsText(sel)} (edite pelo YAML)`)
      : field('Pods atingidos', h('input', {
        value: labelsText(sel), placeholder: 'todos os pods do namespace',
        onchange: (e) => { try { const l = parseLabels(e.target.value); spec.podSelector = Object.keys(l).length ? { matchLabels: l } : {}; notice(''); changed(); } catch (err) { notice(err.message, true); } },
      })),
    has('Ingress') && [
      h('h3', {}, 'Entrada permitida'),
      h('ul', { class: 'rules' }, rules('ingress', 'from')), !spec.ingress?.length && h('p', { class: 'small' }, 'Nenhuma: toda entrada fica bloqueada.'),
      adder('Permitir entrada de…', [
        ...Object.values(INGRESS).map(([t, make]) => [t, () => push('ingress', make())]),
        ['Outro namespace…', () => askNamespace('from', (r) => push('ingress', r))],
        ['IP ou rede…', () => askCIDR('from', (r) => push('ingress', r))],
      ])],
    has('Egress') && [
      h('h3', {}, 'Saída permitida'),
      h('ul', { class: 'rules' }, rules('egress', 'to'), clusterRows), !spec.egress?.length && !clusterRows.length && h('p', { class: 'small' }, 'Nenhuma: toda saída fica bloqueada.'),
      adder('Permitir saída para…', [
        ...Object.values(EGRESS).map(([t, make]) => [t, () => push('egress', make())]),
        ['Service do cluster…', () => askService((r) => push('egress', r))],
        ['Outro namespace…', () => askNamespace('to', (r) => push('egress', r))],
        ['IP ou rede…', () => askCIDR('to', (r) => push('egress', r))],
        ...missing.map((t) => [CLUSTER_EGRESS[t][0], () => { (pol.clusterEgress ??= []).push({ type: t }); redraw(); }]),
      ])]);
}

const PORT_HELP = 'Porta do pod, não a do Service. Exemplos: 8080, 53/UDP, 8000-8100. Vazio libera todas.';
const withPorts = (rule, text) => { const ports = parsePorts(text); return ports.length ? { ...rule, ports } : rule; };
const listId = (id, items) => h('datalist', { id }, items.map((v) => h('option', { value: v })));

function askNamespace(dir, done) {
  const ns = h('input', { required: true, list: 'ns-list' });
  const pods = h('input', { placeholder: 'todos' });
  const ports = h('input', { placeholder: 'todas' });
  dialog(dir === 'from' ? 'Permitir entrada de um namespace' : 'Permitir saída para um namespace', [
    listId('ns-list', state.cluster.namespaces.map((n) => n.name)),
    field('Namespace', ns), field('Labels dos pods', pods, 'chave=valor, separados por vírgula'), field('Portas', ports, PORT_HELP),
  ], 'Adicionar', () => {
    const labels = parseLabels(pods.value);
    done(withPorts({ [dir]: [{ namespaceSelector: nsSel(ns.value.trim()), ...(Object.keys(labels).length && { podSelector: { matchLabels: labels } }) }] }, ports.value));
  });
}
function askCIDR(dir, done) {
  const ip = h('input', { required: true, placeholder: '10.20.30.40 ou 10.20.0.0/16', list: 'ip-list' });
  const ports = h('input', { placeholder: 'todas' });
  dialog(dir === 'from' ? 'Permitir entrada de IPs' : 'Permitir saída para IPs', [
    listId('ip-list', state.cluster.facts.nodes.flatMap((n) => n.ips)),
    field('IPs ou redes', ip, 'Separe por vírgula. Para destinos dentro do cluster, use Service ou namespace: o ClusterIP não funciona aqui.'), field('Portas', ports, PORT_HELP),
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
  const info = h('div', { class: 'small' });
  const find = () => state.cluster.services.find((s) => `${s.namespace}/${s.name}` === input.value.trim());
  input.addEventListener('input', () => {
    const s = find();
    info.replaceChildren(...(s ? [
      s.egress && h('p', {}, ruleText(s.egress, 'to').text), s.note && h('p', {}, s.note),
      s.egress?.ports?.length > 1 && h('div', {}, 'Portas: ', s.egress.ports.map((p, i) => h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: true, value: String(i), name: 'port' }), `${p.port}/${p.protocol}`))),
    ].filter(Boolean) : []));
  });
  dialog('Permitir saída para um Service', [listId('svc-list', state.cluster.services.map((s) => `${s.namespace}/${s.name}`)), field('Service', input), info], 'Adicionar', () => {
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

run(async () => {
  state.me = await api('GET', 'me');
  $('user').textContent = `${state.me.user}${state.me.admin ? '' : ' (somente leitura)'}`;
  if (!state.me.admin) state.tab = 'policies';
  await load();
  render();
})().then(() => { if (!state.me) $('main').replaceChildren(); });
