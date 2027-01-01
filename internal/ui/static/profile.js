// Página de um perfil: onde ele vale, a situação e o motivo em cada namespace, e o YAML.
import { alert, api, button, card, control, details, go, h, link, menu, onLeave, page, resource, run, search, table, tabs, toolbar, yamlView } from './ui.js';
import { STATES, modeText, pending, problems, scope, stateLabel } from './status.js';

const REFRESH = 5000;
// O que fazer em cada situação que não se resolve sozinha.
const NEXT = {
  Conflict: 'Apague ou renomeie a policy que já existe, ou mude o nome da policy no perfil.',
  Blocked: 'Edite o perfil e inclua o namespace em Namespaces de sistema liberados, se for mesmo o que você quer.',
  Error: 'O operador tenta de novo a cada 5 minutos.',
  NotFound: 'Confira o nome. As policies são criadas quando o namespace existir.',
};
const ORDER = ['Conflict', 'Error', 'Blocked', 'NotFound', 'DryRun', 'Applied'];

export function viewProfile(profile, { effectiveness, remove }) {
  let p = profile;
  let text = '';
  let state = '';
  const { name } = p.metadata;
  const top = h('div', { class: 'app-stack' });
  const list = table({
    label: 'Situação nos namespaces',
    columns: [{ title: 'Namespace', sort: (n) => n.name }, { title: 'Situação', sort: (n) => ORDER.indexOf(n.state) }, 'Motivo'],
    items: () => (p.status?.namespaces ?? []).filter((n) => n.name.includes(text) && (!state || n.state === state))
      .sort((a, b) => ORDER.indexOf(a.state) - ORDER.indexOf(b.state) || a.name.localeCompare(b.name)),
    row: (n) => [
      resource('NS', effectiveness && n.state !== 'NotFound' ? link(n.name, 'effectiveness', n.name) : n.name), stateLabel(n.state, STATES[n.state]?.[1] ?? n.state),
      [n.message || h('span', { class: 'app-subtle' }, '—'), NEXT[n.state] && h('div', { class: 'app-subtle' }, NEXT[n.state])],
    ],
    empty: () => (p.status?.namespaces?.length ? 'Nenhum namespace com estes filtros.' : 'O perfil ainda não vale para nenhum namespace.'),
  });
  const states = h('select', { 'aria-label': 'Situação', onchange: (e) => { state = e.target.value; list.draw(); } },
    h('option', { value: '' }, 'Todas as situações'), ORDER.map((s) => h('option', { value: s }, STATES[s][1])));

  const draw = () => {
    const bad = problems(p).length;
    top.replaceChildren(...[
      pending(p) && alert('info', 'O operador ainda está aplicando a última alteração', 'A situação abaixo se atualiza sozinha.'),
      bad > 0 && alert('warning', bad === 1 ? '1 namespace está sem as policies deste perfil' : `${bad} namespaces estão sem as policies deste perfil`, 'O motivo de cada um está na lista.'),
      !scope(p) && alert('info', 'Este perfil ainda não vale para nenhum namespace', 'Escolha onde ele vale em ', link('Namespaces', 'namespaces'), ' ou edite o perfil.'),
      p.spec.mode === 'DryRun' && scope(p) && alert('info', 'Este perfil está em simulação', 'Ele só relata o que faria. Confira a situação e as policies e, se estiverem certas, edite o perfil e mude o modo para aplicar.'),
      card('Detalhes', {}, details([
        ['Modo', modeText(p)], ['Vale para', scope(p) ?? '—'], ['Policies', p.spec.policies.map((x) => x.name).join(', ') || '—'],
        ['Namespaces de sistema liberados', p.spec.allowedSystemNamespaces?.join(', ') || 'nenhum'], ['Namespaces em dia', `${p.status?.appliedNamespaces ?? 0} de ${p.status?.matchedNamespaces ?? 0}`],
      ])),
    ].filter(Boolean));
    list.draw();
  };
  draw();

  let view = 'profile';
  const out = yamlView();
  const yaml = h('div', { class: 'app-stack' });
  const body = () => ({ metadata: { name }, spec: p.spec });
  const showYAML = async () => {
    const mine = view;
    let result;
    try { result = (await api('POST', mine === 'profile' ? 'yaml/render' : 'preview', body())).yaml; } catch (e) { result = e.message; }
    if (mine === view) out.show(result);
  };
  const views = h('div');
  const drawTabs = () => views.replaceChildren(tabs('YAML', [['profile', 'Perfil'], ['preview', 'Policies neste cluster']], view, (k) => {
    view = k; drawTabs(); views.querySelector('[aria-selected=true]').focus(); showYAML();
  }));
  drawTabs();
  yaml.append(views, out);
  showYAML();

  const id = setInterval(async () => {
    try {
      const next = (await api('GET', 'profiles')).find((x) => x.metadata.name === name);
      if (!next || next.metadata.resourceVersion === p.metadata.resourceVersion) return;
      const edited = next.metadata.generation !== p.metadata.generation;
      p = next;
      draw();
      if (edited) showYAML();
    } catch { /* tenta de novo no próximo ciclo */ }
  }, REFRESH);
  onLeave(() => clearInterval(id));
  return page({
    title: name, badge: 'NPP', description: p.spec.description, breadcrumb: [['Perfis', 'profiles']],
    actions: [button('Editar perfil', { variant: 'primary', onclick: () => go('profiles', name, 'edit') }),
      menu(`Ações de ${name}`, [{ text: 'Excluir perfil', danger: true, onclick: run(() => remove(p)) }])],
  }, top, card('Situação nos namespaces', {}, toolbar(search('Filtrar por nome', (v) => { text = v; list.draw(); }), control(states)), list), card('YAML', {}, yaml));
}
