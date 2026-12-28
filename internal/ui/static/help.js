// Ajuda: a versão instalada e os endereços da documentação dela.
import { card, details, h, label, labels, page } from './ui.js';

const REPO = 'https://github.com/luizfao/netpol-operator';
const DOCS = [
  ['docs/quickstart.md', 'Quickstart', 'Instalar e aplicar o primeiro perfil'],
  ['docs/uso.md', 'Guia de uso', 'Criar perfis, liberar destinos, testar e resolver problemas'],
  ['docs/configuracao.md', 'Configuração', 'Campos do perfil, permissões e opções de instalação'],
  ['docs/descoberta.md', 'Descoberta de tráfego', 'Observar um namespace e gerar as policies'],
  ['docs/efetividade.md', 'Efetividade', 'Ler o painel e o monitoramento de bloqueios'],
  ['docs/auditoria.md', 'Auditoria', 'Ver quem alterou o quê e guardar os registros'],
  ['docs/seguranca.md', 'Segurança', 'O que configurar antes de usar em produção'],
  ['CHANGELOG.md', 'Versões', 'O que mudou em cada versão'],
];

// O endereço fica à vista para quem precisa abri-lo em outra máquina.
const item = (url, title, text) => h('li', {}, h('a', { href: url, target: '_blank', rel: 'noopener noreferrer' }, title, h('span', { class: 'pf-v6-screen-reader' }, ' (abre em outra aba)')),
  h('div', {}, text), h('div', { class: 'app-subtle' }, url));
const links = (...items) => h('ul', { class: 'app-links', role: 'list' }, items);

export function view(me) {
  // Só uma release tem tag; as outras imagens usam a documentação da main.
  const release = /^\d+\.\d+\.\d+$/.test(me.version);
  const docs = `${REPO}/blob/${release ? `v${me.version}` : 'main'}`;
  const features = [['Testes de policies', me.policyTests], ['Efetividade', me.effectiveness], ['Descoberta de tráfego', me.discovery]];
  return page({ title: 'Ajuda', description: 'A versão instalada neste cluster e a documentação dela.' },
    card('Sobre', {}, details([
      ['Versão do operador', release ? me.version : me.version ? `${me.version} (não é uma release)` : 'Imagem de desenvolvimento'],
      ['Recursos opcionais', labels(features.map(([name, on]) => label(on ? 'success' : '', `${name}: ${on ? 'ligado' : 'desligado'}`)))],
      ['Seu acesso', [me.admin ? 'Administrador de rede' : 'Só os namespaces a que você tem acesso', me.audit && ', com auditoria']],
    ])),
    card('Documentação', {}, links(DOCS.map(([path, title, text]) => item(`${docs}/${path}`, title, text)))),
    card('Problemas', {}, links(
      item(`${REPO}/issues/new/choose`, 'Relatar um problema', 'Informe a versão acima. A página é pública: não inclua IPs, nomes de namespaces nem outros dados do cluster.'),
      item(`${REPO}/security/advisories/new`, 'Relatar uma vulnerabilidade', 'O relato é privado. Não use a página de problemas para isso.'))));
}
