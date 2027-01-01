// Como a interface descreve um perfil e a situação dele em cada namespace.
import { h, label } from './ui.js';

export const DEFAULT_KEY = 'netpol.luizfao.github.io/profile';
export const STATES = {
  Applied: ['success', 'Aplicado'], DryRun: ['info', 'Simulação'], Blocked: ['warning', 'Bloqueado'],
  NotFound: ['', 'Não existe'], Conflict: ['danger', 'Conflito'], Error: ['danger', 'Erro'],
};
export const stateLabel = (st, text, title) => label(STATES[st]?.[0], text, title);

const PROBLEMS = ['Conflict', 'Error', 'Blocked'];
// problems são os namespaces em que o perfil deveria valer e não vale.
export const problems = (p) => (p.status?.namespaces ?? []).filter((n) => PROBLEMS.includes(n.state));
// pending diz que o status ainda é o de antes da última alteração.
export const pending = (p) => (p.status?.observedGeneration ?? 0) < (p.metadata.generation ?? 0);
export const modeText = (p) => (p.spec.mode === 'DryRun' ? 'Simulação' : 'Aplicar');

// scope mostra onde o perfil vale; undefined quando ele não escolhe nada.
export function scope(p) {
  const { namespaces, annotation } = p.spec;
  if (!namespaces?.length && !annotation) return undefined;
  return [namespaces?.join(', '), annotation && h('div', { class: 'app-subtle' }, 'anotação ', h('code', {}, `${annotation.key || DEFAULT_KEY}=${annotation.value || p.metadata.name}`))];
}
