# Interface: visual e telas novas

A interface segue o console do OpenShift: usa o CSS e as fontes do [PatternFly 6](https://www.patternfly.org), a biblioteca visual do console, sem React nem etapa de build. O motivo está na [decisão 0010](decisoes/0010-visual-do-openshift.md).

| Arquivo em `internal/ui/static` | Conteúdo |
|---|---|
| `ui.js` | Peças prontas: página, tabela, formulário, etiqueta, janela, aviso |
| `app.js` | Menu, endereços e telas de perfis, namespaces, policies e cluster |
| `app.css` | Só o que o PatternFly não tem |
| `home.js` | Visão geral: resumo, próximos passos e o que precisa de atenção |
| `profile.js` | Página de um perfil |
| `status.js` | Nomes e cores das situações de um perfil |
| `help.js` | Ajuda: versão instalada e endereços da documentação |
| `theme.js` | Tema claro ou escuro, conforme o sistema |
| `vendor/patternfly-*` | Parte do PatternFly em uso, gerada por `make patternfly` |

## Criar uma tela

1. Escreva a tela em um arquivo próprio, importando as peças de `./ui.js`.
2. Inclua uma linha em `SCREENS`, no `app.js`.

```js
// static/exemplo.js
import { api, button, label, page, resource, run, search, table, toolbar } from './ui.js';

let itens = [];
let filtro = ''; // fora de view, para continuar ao abrir um item e voltar
export const load = async () => { itens = await api('GET', 'exemplo'); };
export function view() {
  const lista = table({
    label: 'Exemplos',
    columns: [{ title: 'Namespace', sort: (i) => i.namespace }, 'Situação'],
    items: () => itens.filter((i) => i.namespace.includes(filtro)),
    row: (i) => [resource('NS', i.namespace), label('success', 'Ativo')],
  });
  return page({ title: 'Exemplos', description: 'O que esta tela mostra.', actions: button('Criar', { variant: 'primary', onclick: run(criar) }) },
    toolbar(search('Filtrar por namespace', (v) => { filtro = v; lista.draw(); }, filtro)), lista);
}
```

```js
// app.js, em SCREENS
exemplo: { group: 'Segurança', title: 'Exemplos', show: () => state.me.admin, load: exemplo.load, view: exemplo.view },
```

A tela abre em `#/exemplo`. As partes seguintes do endereço chegam como argumentos de `view`: em `#/exemplo/loja/x`, `view('loja', 'x')`. O grupo novo aparece no menu sozinho. `show` só esconde a tela; quem autoriza é a rota no servidor.

Ao trocar de tela, o foco vai para o título, e quem volta de um item continua na altura da lista em que estava. Isso já vem de `page` e do `app.js`.

## Peças

| Para | Use |
|---|---|
| Montar a página | `page({ title, description, breadcrumb, actions, badge }, ...conteúdo)` |
| Separar assuntos | `card(título, { actions }, ...conteúdo)`, `tabs(nome, [[chave, texto]], atual, aoTrocar)` |
| Listar | `table({ label, columns, items, row, empty })`; `.draw()` refaz as linhas e mantém a ordenação e o foco. `empty` pode ser uma função |
| Filtrar | `toolbar(search(texto, aoDigitar), ...)` |
| Mostrar situação | `label('success' \| 'warning' \| 'danger' \| 'info' \| '', texto)` |
| Etiqueta com botão de retirar | `removable(texto, nome do botão, aoRetirar)` |
| Redesenhar sem perder o foco do teclado | `keepFocus(elemento, redesenhar)` |
| Nomear um recurso | `resource('NS' \| 'NP' \| 'NPP' \| 'S' \| 'N' \| 'P' \| 'U' \| 'D', nome ou link)` |
| Mostrar pares nome e valor | `details([[nome, valor]])` |
| Mostrar YAML | `yamlView(texto)`; `.show(texto)` troca o conteúdo |
| Pedir dados | `form(field(texto, h('input'), ajuda), check(texto))`, `columns(...)` lado a lado |
| Usar um campo sem título | `control(h('select', …))` |
| Botões de salvar no pé da página | `footer(...)` |
| Ações de uma linha | `menu(nome, [{ text, onclick, danger }])` |
| Confirmar ou abrir formulário | `dialog(título, corpo, ação, fn, { danger, wide })` |
| Avisar o resultado | `notice(texto, erro)`; dentro da página, `alert(tipo, título, texto)` |
| Lista vazia | `emptyState(título, texto, botão)` |
| Tela que não carregou | nada: se `load` falhar, a tela mostra o motivo e **Tentar de novo** |
| Mudar de tela | `link(texto, ...partes)`, `go(...partes)` |
| Ligar e desligar na hora | `switcher(...)`, a chave do console; veja `effectiveness.js` |
| Atualizar sozinha | `setInterval` que chama `.draw()`, com `onLeave(() => clearInterval(id))` |

## Regras

- Texto vai sempre pelos filhos de `h()`, nunca por `innerHTML`: nomes e labels vêm do cluster.
- A CSP só aceita arquivos do próprio servidor. Não use `style="…"`, scripts na página nem endereços externos.
- Cor e espaço saem das variáveis `--pf-t--global--*`, para o tema escuro funcionar.
- Cada tela tem um só botão `primary`. O que apaga ou pode derrubar algo pede confirmação com `danger: true`.
- O que muda policies no cluster passa por `confirmImpact`, no `app.js`, que mostra os namespaces antes ([0023](decisoes/0023-conferir-antes-de-aplicar.md)).
- Documento novo que interesse a quem usa entra também em `DOCS`, no `help.js`.
- Não use o logotipo da Red Hat ou do OpenShift: o projeto não é um produto deles.

## Testar

`make test-ui` abre as telas no Chromium e as usa como uma pessoa. Precisa de Node.js e, na primeira vez, do navegador:

```sh
cd test/ui && npm ci --ignore-scripts && npx playwright install --only-shell chromium
```

- As páginas e a API são as do operador, com um cluster fictício em memória (`test/ui/server`). Ele é recriado antes de cada teste. O controlador não roda: a situação dos perfis é a que está no `main.go`.
- Importe `test` de `./base.js`: ele falha se a página der um erro ou tentar algo que a CSP bloqueia. `accessible(page)` confere a acessibilidade com o axe.
- Para simular uma falha ou um usuário com menos acesso, use `page.route('**/api/…')`. Isso testa só a tela; a permissão se testa em Go, em `internal/ui`.
- Tela nova ou mudança de comportamento vem com um teste. Confira também no tema escuro e em uma janela de 390 px.

## Atualizar o PatternFly

Mude a versão em `hack/patternfly/package.json`, rode `make patternfly` (precisa de Node.js) e ajuste o endereço em `index.html`. Para usar um componente que ainda não está na lista, inclua-o em `hack/patternfly/build.mjs`.
