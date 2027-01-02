// Visão geral: o resumo do cluster, o que precisa de atenção e os próximos passos.
import { alert, api, card, h, label, link, page, resource } from './ui.js';
import { meter, tile } from './effectiveness.js';
import { STATES, problems, stateLabel } from './status.js';

let data;
// Um recurso desligado, sem permissão ou que falhou vira null: o resto da tela continua valendo.
const optional = (on, path) => (on ? api('GET', path).catch(() => null) : null);
export async function load(me) {
  const [profiles, policies, cluster, tests, discovery, effect] = await Promise.all([
    api('GET', 'profiles'), api('GET', 'policies'), optional(true, 'cluster'),
    optional(me.policyTests, 'tests'), optional(me.discovery, 'discovery'), optional(me.effectiveness, 'effectiveness'),
  ]);
  data = { profiles, policies, cluster, tests, discovery, effect };
}

const subtle = (...text) => h('div', { class: 'app-subtle' }, text);
const plural = (n, one, many) => `${n.toLocaleString('pt-BR')} ${n === 1 ? one : many}`;
const all = (p) => p.status?.namespaces ?? [];

function tiles() {
  const { profiles, policies, cluster, effect } = data;
  const isolated = new Set(policies.filter((x) => x.profile).map((x) => x.namespace));
  const apps = cluster?.namespaces.filter((n) => !n.system);
  const covered = apps?.filter((n) => isolated.has(n.name)).length;
  const dry = profiles.filter((p) => p.spec.mode === 'DryRun').length;
  const pods = effect?.total.pods;
  const percent = (n) => Math.floor((100 * n) / pods);
  return [
    tile('Aplicações com policies de um perfil', apps ? `${covered} de ${apps.length}` : '—', apps?.length > 0 && meter(Math.floor((100 * covered) / apps.length), 'Aplicações com policies de um perfil'),
      subtle(apps ? 'namespaces de aplicação. ' : 'Não foi possível ler os namespaces. ', link('Ver namespaces', 'namespaces'))),
    tile('Perfis', String(profiles.length), subtle(dry ? `${dry} em simulação. ` : '', link('Ver perfis', 'profiles'))),
    effect && tile('Pods protegidos', pods ? `${percent(effect.total.ingress)}% / ${percent(effect.total.egress)}%` : '—', subtle(pods ? 'na entrada e na saída. ' : 'Nenhum pod de aplicação em execução. ', link('Ver efetividade', 'effectiveness'))),
    effect && tile('Bloqueios nas últimas 24 horas', effect.namespaces.some((n) => n.logging.enabled) ? effect.namespaces.reduce((s, n) => s + n.blocked, 0).toLocaleString('pt-BR') : '—',
      subtle(effect.namespaces.some((n) => n.logging.enabled) ? 'nos namespaces monitorados' : 'Nenhum namespace é monitorado')),
  ].filter(Boolean);
}

function attention() {
  const { profiles, cluster, tests } = data;
  const last = new Map(); // só o teste mais novo de cada namespace conta; a lista vem do mais novo para o mais antigo
  for (const t of tests ?? []) if (t.status?.completionTime && !last.has(t.metadata.namespace)) last.set(t.metadata.namespace, t);
  const items = [
    ...profiles.filter((p) => problems(p).length).map((p) => {
      const states = Object.entries(Object.groupBy(problems(p), (n) => n.state));
      return [resource('NPP', link(p.metadata.name, 'profiles', p.metadata.name)), h('div', { class: 'app-labels' }, states.map(([s, l]) => stateLabel(s, `${STATES[s][1]}: ${l.length}`))),
        subtle(problems(p).length === 1 ? 'Um namespace está sem as policies. Abra o perfil para ver o motivo.' : 'Há namespaces sem as policies. Abra o perfil para ver o motivo de cada um.')];
    }),
    ...[...last.values()].filter((t) => t.status.failed).map((t) => [resource('NS', link(t.metadata.namespace, 'tests', t.metadata.namespace, t.metadata.name)),
      label('danger', plural(t.status.failed, 'conexão divergente', 'conexões divergentes')), subtle('No último teste, o tráfego não seguiu as policies.')]),
    ...(cluster?.facts.warnings.length ? [[link('Endereços e Services', 'cluster'), label('warning', plural(cluster.facts.warnings.length, 'aviso', 'avisos')), subtle('O operador não encontrou todos os endereços do cluster.')]] : []),
  ];
  return card('Precisa de atenção', {},
    !cluster && alert('warning', 'O operador não conseguiu ler os endereços do cluster', 'As policies já aplicadas continuam como estão. Veja o motivo em ', link('Endereços e Services', 'cluster'), '.'),
    items.length ? h('ul', { class: 'app-rules', role: 'list' }, items.map((i) => h('li', {}, h('div', {}, i)))) : cluster && h('p', {}, 'Nada no momento.'));
}

// steps devolve [título, texto, feito, destino]. feito undefined é um passo que a tela não consegue conferir.
function steps(me) {
  const { profiles, tests, discovery, effect } = data;
  const chosen = profiles.filter((p) => all(p).some((n) => n.state !== 'NotFound'));
  const applied = profiles.some((p) => all(p).some((n) => n.state === 'Applied'));
  return [
    me.discovery && ['Descobrir o tráfego', 'Observe uma aplicação por alguns dias e gere um perfil que libera só o que ela usa.', discovery ? discovery.collections.length > 0 : undefined, ['Descoberta de tráfego', 'discovery'], true],
    ['Ter um perfil', 'O perfil reúne as policies. Comece pelo que a instalação já traz ou crie um.', profiles.length > 0, ['Perfis', 'profiles']],
    ['Escolher os namespaces', 'Selecione as aplicações em que o perfil vale. Comece por uma que não seja crítica.', chosen.length > 0, ['Namespaces', 'namespaces']],
    ['Conferir a simulação e aplicar', 'Veja no perfil o que seria criado em cada namespace. Se estiver certo, edite o perfil e mude o modo para aplicar.', applied, chosen.length ? [chosen[0].metadata.name, 'profiles', chosen[0].metadata.name] : ['Perfis', 'profiles']],
    me.policyTests && ['Testar', 'Conexões reais mostram se o tráfego segue as policies.', tests ? tests.some((t) => t.status?.completionTime) : undefined, ['Testes', 'tests']],
    me.effectiveness && ['Acompanhar os bloqueios', 'Ligue o monitoramento para achar acessos legítimos que faltou liberar.', effect ? effect.namespaces.some((n) => n.logging.enabled) : undefined, ['Efetividade', 'effectiveness']],
  ].filter(Boolean);
}

function nextSteps(me) {
  const list = steps(me);
  const next = list.find(([, , done, , extra]) => done === false && !extra);
  return card('Próximos passos', {}, !next && h('p', {}, list.some(([, , done]) => done === undefined) ? 'Não foi possível conferir todos os passos agora.' : 'Tudo pronto. Repita os passos para cada aplicação nova.'),
    h('ol', { class: 'app-steps' }, list.map((s) => {
      const [title, text, done, [name, ...to], extra] = s;
      return h('li', { 'aria-current': s === next && 'step' }, h('div', { class: 'app-labels' }, h('strong', {}, title),
        done ? label('success', 'Feito') : s === next ? label('info', 'Próximo') : extra && label('', 'Opcional')), h('div', {}, text), link(`Abrir ${name}`, ...to));
    })));
}

export const view = (me) => page({ title: 'Visão geral', description: 'O isolamento de rede deste cluster e o que fazer a seguir.' },
  h('div', { class: 'app-tiles' }, tiles()), h('div', { class: 'app-home' }, nextSteps(me), attention()));
