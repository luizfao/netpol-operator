// Tela de descoberta de tráfego: liga coletas, acompanha as conexões e as exporta.
import {
  alert, api, button, card, check, control, details, dialog, emptyState, field, form, go, h, label, link, menu, notice,
  onLeave, page, resource, run, search, table, toolbar, yamlView,
} from './ui.js';

let data = { namespaces: [], collections: [] };
export const load = async () => { data = await api('GET', 'discovery'); };

const DURATIONS = [[60, '1 hora'], [240, '4 horas'], [1440, '1 dia'], [4320, '3 dias'], [10080, '7 dias'], [43200, '30 dias']];
const REFRESH = 5000;
const STALE = 3 * 60 * 1000;
const when = (t) => (t ? new Date(t).toLocaleString('pt-BR', { dateStyle: 'short', timeStyle: 'short' }) : '—');
const subtle = (...text) => h('div', { class: 'app-subtle' }, text);
const path = (ns, action = '') => `discovery/${encodeURIComponent(ns)}${action && `/${action}`}`;
const running = (c) => c.active && new Date(c.endsAt) > new Date();
const status = (c) => (running(c) ? label('info', 'Coletando') : label('', 'Parada'));

const KINDS = { Deployment: 'D', StatefulSet: 'SS', DaemonSet: 'DS', DeploymentConfig: 'DC', ReplicaSet: 'RS', Job: 'J', CronJob: 'CJ', Pod: 'P', Service: 'S', Node: 'N' };
const workload = (w) => (KINDS[w.kind] ? resource(KINDS[w.kind], w.name) : w.kind ? `${w.kind} ${w.name}` : w.name);

function sourceAlert(lastFlow, active) {
  if (!lastFlow) return active && alert('warning', 'Nenhum dado recebido ainda', 'O Network Observability não enviou nada desde que o operador iniciou. Se isso durar mais de alguns minutos, confira o exportador no FlowCollector.');
  if (Date.now() - new Date(lastFlow) > STALE) return alert('warning', 'O envio de dados parou', `O último dado do Network Observability chegou em ${when(lastFlow)}. O tráfego de agora não está sendo registrado.`);
  return null;
}
const memoryAlert = () => !data.persistent && alert('info', 'As coletas ficam só em memória', 'O operador está sem armazenamento, e um reinício apaga o que foi coletado.');

// start serve para uma coleta nova, para continuar e para recomeçar.
function start(ns, { reset = false } = {}) {
  const names = data.namespaces.map((n) => n.name);
  const which = h('select', { disabled: !!ns }, (ns ? [ns] : names).map((n) => h('option', {}, n)));
  const time = h('select', {}, DURATIONS.map(([v, t]) => h('option', { value: String(v), selected: v === 1440 }, t)));
  const existing = (n) => data.collections.find((c) => c.namespace === n);
  const again = check('Apagar o que já foi coletado e começar do zero', { checked: reset });
  const showAgain = () => { again.style.display = existing(which.value) ? '' : 'none'; };
  which.addEventListener('change', showAgain);
  showAgain();
  dialog(ns ? `Coletar tráfego de ${ns}` : 'Nova coleta', form(
    field('Namespace', which),
    field('Duração', time, 'Escolha um período que inclua rotinas menos frequentes, como fechamentos e backups. O que não acontecer durante a coleta ficará bloqueado pelas policies geradas.'),
    again), 'Iniciar coleta', async () => {
    const target = which.value;
    const clean = !!existing(target) && again.querySelector('input').checked;
    await api('POST', path(target, 'start'), { minutes: +time.value, reset: clean });
    go('discovery', target);
    notice(`Coleta iniciada em ${target}.`);
  });
}
const confirmDelete = (ns) => dialog(`Apagar a coleta de ${ns}?`, h('p', {}, 'As conexões registradas serão perdidas. As policies já aplicadas não mudam.'), 'Apagar', async () => {
  await api('DELETE', path(ns)); go('discovery'); notice(`Coleta de ${ns} apagada.`);
}, { danger: true });

// openProfile leva um perfil gerado para o editor; só administradores o recebem.
export function view(openProfile, ns) {
  return ns ? viewCollection(openProfile, ns) : viewList();
}

function viewList() {
  const title = 'Descoberta de tráfego';
  const description = 'Registra por um tempo com quem um namespace se comunica e gera policies que liberam só isso.';
  if (!data.namespaces.length && !data.collections.length) return page({ title, description }, emptyState('Nenhum namespace disponível', 'Você precisa gerenciar as NetworkPolicies de um namespace para coletar o tráfego dele.'));
  const create = button('Nova coleta', { variant: 'primary', onclick: () => start() });
  if (!data.collections.length) return page({ title, description }, memoryAlert(), emptyState('Nenhuma coleta ainda', 'A coleta só observa: nada é bloqueado nem alterado no namespace.', create));
  let filter = '';
  const list = table({
    label: 'Coletas',
    columns: [{ title: 'Namespace', sort: (c) => c.namespace }, 'Situação', { title: 'Conexões', sort: (c) => c.connections }, { title: 'Início', sort: (c) => c.startedAt }, { title: 'Fim', sort: (c) => c.endsAt }, 'Iniciada por', { title: '', narrow: true }],
    items: () => data.collections.filter((c) => c.namespace.includes(filter)),
    row: (c) => [
      resource('NS', link(c.namespace, 'discovery', c.namespace)), status(c), String(c.connections), when(c.startedAt), when(c.stoppedAt ?? c.endsAt), c.startedBy,
      menu(`Ações de ${c.namespace}`, [{ text: 'Coletar de novo', onclick: () => start(c.namespace) }, { text: 'Apagar coleta', danger: true, onclick: () => confirmDelete(c.namespace) }]),
    ],
  });
  const id = setInterval(async () => { try { await load(); list.draw(); } catch { /* tenta de novo no próximo ciclo */ } }, REFRESH);
  onLeave(() => clearInterval(id));
  return page({ title, description, actions: create }, sourceAlert(data.lastFlow, data.collections.some(running)), memoryAlert(),
    toolbar(search('Filtrar por namespace', (v) => { filter = v; list.draw(); })), list);
}

const CLASSES = {
  api: 'API do cluster', routes: 'Rotas do cluster', node: 'Rede dos nós', external: 'Fora do cluster', unknown: 'IP interno não identificado',
};

function viewCollection(openProfile, ns) {
  let current = null;
  let rev = '0';
  let filter = '';
  let direction = '';
  const chosen = new Map(); // escolhas da pessoa; o resto segue a sugestão do servidor
  const isChosen = (r) => !r.problem && (chosen.get(r.id) ?? r.suggested);

  const actions = h('div', { class: 'app-actions' });
  const top = h('div', { class: 'app-stack' });
  const names = h('div');
  const repeated = h('div');
  const count = h('span', { class: 'app-subtle' });
  // Os acessos repetidos, sem o nome do pod, ficam fora da lista e da conta.
  const rows = () => (current?.rows ?? []).filter((r) => !r.repeats);
  const updateCount = () => { count.textContent = `${rows().filter(isChosen).length} de ${rows().length} conexões serão liberadas`; };
  const peer = (r) => {
    if (r.class === 'api' || r.class === 'routes') return [CLASSES[r.class], subtle(r.peer.name)];
    if (r.class === 'node' && r.direction === 'ingress') return [CLASSES.node, subtle('inclui as sondas do kubelet')];
    if (r.peer.namespace) return [workload(r.peer), subtle(r.peer.namespace, r.service && ` · pelo Service ${r.service}`)];
    return [r.peer.name, subtle(CLASSES[r.class])];
  };
  // Fora do cluster, o IP já é o nome do outro lado.
  const ips = (r) => (r.ips.length === 1 && r.ips[0] === r.peer.name ? '—' : `${r.ips.slice(0, 3).join(', ')}${r.ips.length > 3 ? ` e mais ${r.ips.length - 3}` : ''}`);
  const text = (r) => [r.local.name, r.peer.name, r.peer.namespace, r.service, r.port, r.protocol, ...r.ips, ...(r.names ?? [])].join(' ').toLowerCase();
  const list = table({
    label: 'Conexões',
    columns: [{ title: '', hidden: 'Liberar', narrow: true }, { title: 'Sentido', sort: (r) => r.direction }, { title: 'Workload', sort: (r) => r.local.name }, { title: 'Outro lado', sort: (r) => `${r.peer.namespace ?? ''}/${r.peer.name}` }, 'IPs', { title: 'Porta', sort: (r) => r.port }, 'Nomes DNS', 'Situação', { title: 'Última vez', sort: (r) => r.lastSeen }],
    items: () => rows().filter((r) => (!direction || r.direction === direction) && text(r).includes(filter)),
    row: (r) => [
      check('', { 'aria-label': `Liberar ${r.local.name} e ${r.peer.name}, porta ${r.port}`, checked: isChosen(r), disabled: !!r.problem, onchange: (e) => { chosen.set(r.id, e.target.checked); updateCount(); } }),
      r.direction === 'ingress' ? 'Entrada' : 'Saída', workload(r.local), peer(r),
      ips(r), `${r.port}/${r.protocol}`, r.names?.join(', ') || h('span', { class: 'app-subtle' }, '—'),
      r.problem ? [label('warning', 'Não exportável'), subtle(r.problem)] : r.guess ? label('warning', 'Sentido incerto', 'A coleta não viu o início desta conexão, e não se sabe quem a iniciou. Uma conexão nova esclarece.') : r.answered || r.protocol !== 'TCP' ? label('success', 'Em uso') : label('warning', 'Sem resposta', 'O destino recusou ou algo bloqueou a conexão. Marque só se ela for legítima.'),
      when(r.lastSeen),
    ],
    empty: 'Nenhuma conexão registrada até agora.',
  });
  list.classList.add('app-traffic');

  const act = (action, message) => run(async () => { await api('POST', path(ns, action)); notice(message); await refresh(); });
  const draw = (lastFlow) => {
    const on = running(current);
    actions.replaceChildren(
      button('Gerar policies', { variant: 'primary', disabled: !current.rows.length, onclick: run(exportRows) }),
      on ? button('Parar coleta', { onclick: act('stop', 'Coleta parada. Os dados continuam aqui.') }) : button('Continuar coleta', { onclick: () => start(ns) }),
      menu('Mais ações', [{ text: 'Recomeçar do zero', danger: true, onclick: () => start(ns, { reset: true }) }, { text: 'Apagar coleta', danger: true, onclick: () => confirmDelete(ns) }]));
    top.replaceChildren(...[
      on && sourceAlert(lastFlow, true), memoryAlert(),
      rows().some((r) => r.guess && !r.problem) && alert('info', 'Há conexões de sentido incerto', 'A coleta não viu o início delas, e elas vêm desmarcadas. Continue a coleta e espere conexões novas. Se elas não vierem, reinicie os pods.'),
      current.truncated && alert('warning', 'A coleta atingiu o limite', 'Há conexões ou nomes demais, e parte do tráfego não foi registrada. As policies geradas podem bloquear algo legítimo.'),
      card('Coleta', {}, details([['Situação', status(current)], ['Início', when(current.startedAt)], [on ? 'Termina em' : 'Terminou em', when(current.stoppedAt ?? current.endsAt)], ['Iniciada por', current.startedBy]])),
    ].filter(Boolean));
    drawRepeated();
    names.replaceChildren(...(current.unmatchedNames.length ? [card('Nomes consultados sem IP associado', {},
      h('p', { class: 'app-subtle' }, 'O namespace consultou estes nomes, mas nenhuma conexão vista usa os IPs deles. Nomes com mais de 30 caracteres chegam sem o final, como cloudresourcemanager no lugar de cloudresourcemanager.googleapis.com, e também aparecem aqui.'),
      h('p', {}, current.unmatchedNames.join(', ')))] : []));
    const focused = list.contains(document.activeElement) && document.activeElement.getAttribute('aria-label');
    list.draw();
    if (focused) list.querySelector(`[aria-label="${CSS.escape(focused)}"]`)?.focus();
    updateCount();
  };
  function drawRepeated() {
    const items = current.rows.filter((r) => r.repeats);
    const byId = new Map(current.rows.map((r) => [r.id, r]));
    const open = repeated.querySelector('details')?.open;
    const inside = repeated.contains(document.activeElement);
    repeated.replaceChildren(...(items.length ? [card('Acessos repetidos, sem o nome do pod', {},
      h('p', { class: 'app-subtle' }, 'O pod foi criado ou apagado durante a coleta, e parte do tráfego dele chegou só com o IP. Os mesmos acessos já estão na lista acima, com o nome. Não é preciso fazer nada.'),
      h('details', { open }, h('summary', {}, items.length === 1 ? 'Ver o acesso repetido' : `Ver os ${items.length} acessos repetidos`),
        h('ul', {}, items.map((r) => { const same = byId.get(r.repeats); return h('li', {}, `${r.local.name} e ${r.peer.name}: o mesmo que ${same.direction === 'ingress' ? 'a entrada de' : 'a saída para'} ${same.peer.name}, porta ${same.port}/${same.protocol}`); }))))] : []));
    if (inside) repeated.querySelector('summary')?.focus();
  }
  async function refresh() {
    const res = await api('GET', `${path(ns)}?rev=${rev}`);
    rev = res.rev;
    if (res.view) current = res.view;
    // Não redesenha sob um menu aberto.
    if (current && (res.view || !document.querySelector('.app-menu:popover-open'))) draw(res.lastFlow);
  }
  async function exportRows() {
    const out = await api('POST', path(ns, 'export'), { ids: current.rows.filter(isChosen).map((r) => r.id) });
    const left = rows().filter((r) => !isChosen(r)).length;
    dialog(`Policies para ${ns}`, [
      alert('info', 'Nada foi aplicado ainda', `As policies bloqueiam todo o tráfego do namespace, exceto o que está marcado.${left ? ` Conexões desmarcadas ou não exportáveis, que ficarão bloqueadas: ${left}.` : ''}`),
      out.notes.length > 0 && alert('warning', 'Confira antes de aplicar', h('ul', {}, out.notes.map((n) => h('li', {}, n)))),
      yamlView(out.yaml, 'NetworkPolicies geradas'),
      !openProfile && h('p', {}, 'Copie o YAML e aplique com oc apply. Seu acesso permite alterar as policies deste namespace.'),
    ].filter(Boolean), openProfile ? 'Abrir como perfil' : 'Concluir', () => openProfile?.(out.profile), { wide: true });
  }

  const id = setInterval(() => refresh().catch(() => {}), REFRESH);
  onLeave(() => clearInterval(id));
  run(refresh)();
  return page({ title: ns, badge: 'NS', breadcrumb: [['Descoberta de tráfego', 'discovery']], actions }, top,
    toolbar(search('Filtrar por nome, IP ou porta', (v) => { filter = v; list.draw(); }),
      control(h('select', { 'aria-label': 'Sentido', onchange: (e) => { direction = e.target.value; list.draw(); } }, [['', 'Entrada e saída'], ['ingress', 'Só entrada'], ['egress', 'Só saída']].map(([v, t]) => h('option', { value: v }, t)))), count),
    list, repeated, names);
}
