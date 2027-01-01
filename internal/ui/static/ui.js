// Peças visuais da interface, no padrão do console do OpenShift (PatternFly 6).
// As telas montam a página só com estas funções; ver docs/interface.md.
export const $ = (id) => document.getElementById(id);

// h cria elementos; textos sempre entram como texto, nunca como HTML.
export function h(tag, props = {}, ...children) {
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

export async function api(method, path, body) {
  const res = await fetch(`api/${path}`, {
    method,
    headers: { 'X-Netpol-Ui': '1', ...(body && { 'Content-Type': 'application/json' }) },
    body: body && JSON.stringify(body),
  });
  const data = await res.json().catch(() => ({ error: `Resposta inesperada do servidor (HTTP ${res.status}). Recarregue a página.` }));
  if (!res.ok) throw Object.assign(new Error(data.error || `HTTP ${res.status}`), { status: res.status });
  return data;
}

let lastId = 0;
const newId = () => `ui-${++lastId}`;

// Cada endereço é #/tela/parte/parte. go muda de tela ou recarrega a atual.
export const href = (...parts) => `#/${parts.map(encodeURIComponent).join('/')}`;
export function go(...parts) {
  if (location.hash === href(...parts)) dispatchEvent(new HashChangeEvent('hashchange'));
  else location.hash = href(...parts);
}

// onLeave registra uma limpeza (timer, conexão) para quando a tela atual sair.
const cleanups = [];
export const onLeave = (fn) => { cleanups.push(fn); };
export const leave = () => { for (const fn of cleanups.splice(0)) fn(); };

// ---------------------------------------------------------------- foco

const FOCUSABLE = 'a[href], button, input, select, textarea, [tabindex="0"]';
const focusables = (root) => [...root.querySelectorAll(FOCUSABLE)].filter((el) => !el.disabled && !el.closest('[popover]:not(:popover-open)'));
const nameOf = (el) => `${el.tagName} ${el.getAttribute('aria-label') ?? el.labels?.[0]?.textContent ?? el.textContent}`;

// rememberFocus guarda onde o foco está dentro de root e devolve uma função que o põe de volta depois
// de a tela ser redesenhada: no elemento de mesmo nome ou, se ele saiu, no que ficou no lugar dele.
export function rememberFocus(root, el = document.activeElement) {
  if (!el || !root.contains(el)) return () => {};
  const all = focusables(root);
  const at = all.indexOf(el);
  const name = nameOf(el);
  const nth = all.filter((x) => nameOf(x) === name).indexOf(el);
  return () => {
    if (root.contains(el) && !el.disabled) { el.focus({ preventScroll: true }); return; }
    const now = focusables(root);
    (now.filter((x) => nameOf(x) === name)[nth] ?? now[Math.min(Math.max(at, 0), now.length - 1)])?.focus({ preventScroll: true });
  };
}
export function keepFocus(root, draw) { const restore = rememberFocus(root); draw(); restore(); }

// ---------------------------------------------------------------- ícones (PatternFly, MIT)

export const ICONS = {
  success: ['0 0 32 32', 'M16 1C7.729 1 1 7.729 1 16s6.729 15 15 15 15-6.729 15-15S24.271 1 16 1Zm7.795 11.795-8.646 8.646c-.317.317-.733.475-1.149.475s-.832-.158-1.149-.475l-4.646-4.646a1.126 1.126 0 0 1 1.591-1.591l4.205 4.205 8.205-8.205a1.126 1.126 0 0 1 1.591 1.591Z'],
  warning: ['0 0 32 32', 'm31.874 28.514-15.011-27a1.001 1.001 0 0 0-1.748 0l-15.011 27A1 1 0 0 0 .978 30H31a1 1 0 0 0 .874-1.486ZM14.5 12a1.5 1.5 0 0 1 3 0v5a1.5 1.5 0 0 1-3 0v-5ZM16 26.001a2 2 0 1 1-.001-3.999A2 2 0 0 1 16 26.001Z'],
  danger: ['0 0 32 32', 'M16 1C7.729 1 1 7.729 1 16s6.729 15 15 15 15-6.729 15-15S24.271 1 16 1Zm-1.5 8a1.5 1.5 0 1 1 3 0v7a1.5 1.5 0 1 1-3 0V9ZM16 25.001a2 2 0 1 1-.001-3.999A2 2 0 0 1 16 25.001Z'],
  info: ['0 0 32 32', 'M16 1C7.729 1 1 7.729 1 16s6.729 15 15 15 15-6.729 15-15S24.271 1 16 1Zm1.5 22a1.5 1.5 0 1 1-3 0v-5.157l-.188.04a1.5 1.5 0 0 1-.625-2.934l1.956-.416c.112-.024.223-.032.333-.03l.024-.002a1.5 1.5 0 0 1 1.5 1.5v7Zm-.08-12.58c-.38.37-.89.58-1.42.58a1.998 1.998 0 0 1-1.851-2.76c.051-.13.11-.24.19-.35.07-.11.15-.21.25-.3.74-.75 2.08-.75 2.83 0 .09.09.17.19.24.3.08.11.14.22.189.35.05.12.09.24.11.37.03.13.04.26.04.39 0 .53-.21 1.04-.58 1.42Z'],
  search: ['0 0 32 32', 'm30.796 29.205-8.557-8.557A11.945 11.945 0 0 0 25 13c0-6.617-5.383-12-12-12S1 6.383 1 13s5.383 12 12 12c2.904 0 5.57-1.038 7.648-2.761l8.556 8.556a1.122 1.122 0 0 0 1.592 0 1.127 1.127 0 0 0 0-1.591ZM3 13C3 7.486 7.486 3 13 3s10 4.486 10 10-4.486 10-10 10S3 18.514 3 13Z'],
  close: ['0 0 20 20', 'M17.8 16.2 11.59 10l6.21-6.21c.42-.46.39-1.17-.07-1.59-.43-.4-1.09-.4-1.52 0l-6.2 6.2-6.22-6.19c-.44-.44-1.15-.44-1.59 0-.44.44-.44 1.15 0 1.59l6.2 6.21-6.2 6.2c-.42.46-.39 1.17.07 1.59.43.4 1.09.4 1.52 0L10 11.59l6.2 6.2c.44.44 1.15.44 1.59 0 .44-.45.44-1.16 0-1.6Z'],
  chevron: ['0 0 20 20', 'M14.35 8.94 6.71 1.29l-.02-.02c-.4-.38-1.03-.37-1.41.02-.38.4-.37 1.03.02 1.41l7.29 7.29-7.29 7.29a1.003 1.003 0 0 0 1.42 1.42l7.65-7.65c.59-.59.59-1.54 0-2.12Z'],
  caret: ['0 0 20 20', 'm17.65 8.76-6.674 5.72a1.496 1.496 0 0 1-.976.365c-.347 0-.694-.122-.978-.366l-6.673-5.72A1 1 0 0 1 3 7h14a1 1 0 0 1 .65 1.76Z'],
  select: ['0 0 32 32', 'M29.707 11.707 17.061 24.353c-.292.292-.677.438-1.061.438s-.769-.146-1.061-.438L2.293 11.707A1 1 0 0 1 3 10h26a1 1 0 0 1 .707 1.707Z'],
  kebab: ['0 0 32 32', 'M12.25 5c0-2.068 1.683-3.75 3.75-3.75S19.75 2.932 19.75 5 18.067 8.75 16 8.75 12.25 7.068 12.25 5ZM16 12.25c-2.067 0-3.75 1.682-3.75 3.75s1.683 3.75 3.75 3.75 3.75-1.682 3.75-3.75-1.683-3.75-3.75-3.75Zm0 11c-2.067 0-3.75 1.682-3.75 3.75s1.683 3.75 3.75 3.75 3.75-1.682 3.75-3.75-1.683-3.75-3.75-3.75Z'],
  sort: ['0 0 32 32', 'M30 16a1 1 0 0 1-1 1H15a1 1 0 0 1 0-2h14a1 1 0 0 1 1 1Zm-5 5H15a1 1 0 1 0 0 2h10a1 1 0 1 0 0-2Zm-4 6h-6a1 1 0 1 0 0 2h6a1 1 0 1 0 0-2Zm-6-17a.999.999 0 0 0 .707-1.707l-5.646-5.646a1.501 1.501 0 0 0-2.121 0L2.294 8.293a.999.999 0 1 0 1.414 1.414l4.293-4.293V29a1 1 0 1 0 2 0V5.414l4.293 4.293a.997.997 0 0 0 .707.293Z'],
  copy: ['0 0 448 512', 'M320 448v40c0 13.255-10.745 24-24 24H24c-13.255 0-24-10.745-24-24V120c0-13.255 10.745-24 24-24h72v296c0 30.879 25.121 56 56 56h168zm0-344V0H152c-13.255 0-24 10.745-24 24v368c0 13.255 10.745 24 24 24h272c13.255 0 24-10.745 24-24V128H344c-13.2 0-24-10.8-24-24zm120.971-31.029L375.029 7.029A24 24 0 0 0 358.059 0H352v96h96v-6.059a24 24 0 0 0-7.029-16.97z'],
  cube: ['0 0 32 32', 'M29 9.072v13.855c0 .357-.19.688-.5.866l-12 6.929a1 1 0 0 1-1 0l-12-6.929a1 1 0 0 1-.5-.866V9.072c0-.357.19-.688.5-.866l12-6.929a1.003 1.003 0 0 1 1 0l12 6.929a1 1 0 0 1 .5.866Z'],
  cubes: ['0 0 32 32', 'm29.5 17.01-6-3.464V6.62a.998.998 0 0 0-.5-.866l-6.5-3.753a1.003 1.003 0 0 0-1 0L9 5.754a1 1 0 0 0-.5.866v6.926l-6 3.464a1 1 0 0 0-.5.866v7.505c0 .357.19.688.5.866L9 30a1.003 1.003 0 0 0 1 0l6-3.464L22 30a1.003 1.003 0 0 0 1 0l6.5-3.753a1 1 0 0 0 .5-.866v-7.505a.998.998 0 0 0-.5-.866ZM16 4.021l5.5 3.176v6.349L16 16.722l-5.5-3.176V7.197L16 4.021ZM9.5 27.979 4 24.803v-6.351l5.499-3.175L15 18.453v6.349l-5.5 3.176ZM28 24.804l-5.5 3.176-5.5-3.176v-6.349l5.501-3.176L28 18.454v6.351Z'],
};
export function icon(name) {
  const [viewBox, d] = ICONS[name];
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  for (const [k, v] of Object.entries({ class: 'pf-v6-svg', fill: 'currentColor', viewBox, width: '1em', height: '1em', 'aria-hidden': 'true' })) svg.setAttribute(k, v);
  svg.append(document.createElementNS('http://www.w3.org/2000/svg', 'path'));
  svg.firstChild.setAttribute('d', d);
  return svg;
}

// ---------------------------------------------------------------- avisos e ações

const KINDS = { success: 'Sucesso', warning: 'Atenção', danger: 'Erro', info: 'Informação' };

// alert fica dentro da página. kind: success, warning, danger ou info.
export function alert(kind, title, ...body) {
  return h('div', { class: `pf-v6-c-alert pf-m-inline pf-m-${kind}` },
    h('div', { class: 'pf-v6-c-alert__icon' }, icon(kind)),
    h('p', { class: 'pf-v6-c-alert__title' }, h('span', { class: 'pf-v6-screen-reader' }, `${KINDS[kind]}: `), title),
    body.length > 0 && h('div', { class: 'pf-v6-c-alert__description' }, body));
}

// notice mostra o resultado da última ação no canto da tela; texto vazio limpa.
export function notice(text, bad = false) {
  if (!text) { $('notice').replaceChildren(); return; }
  const el = alert(bad ? 'danger' : 'success', text);
  el.classList.remove('pf-m-inline');
  el.append(h('div', { class: 'pf-v6-c-alert__action' }, button('', { variant: 'plain', icon: 'close', 'aria-label': 'Fechar aviso', onclick: () => notice('') })));
  $('notice').replaceChildren(h('li', { class: 'pf-v6-c-alert-group__item' }, el));
}

// run executa uma ação do usuário com o botão travado e mostra a falha.
let trigger = null; // o botão que iniciou a ação; travado, ele perde o foco
export const run = (fn) => async (ev) => {
  const btn = ev?.currentTarget;
  const focused = btn && btn === document.activeElement;
  if (btn) btn.disabled = true;
  if (btn instanceof HTMLElement) trigger = btn; // hashchange chega aqui com a própria janela
  try { await fn(ev); } catch (e) { notice(e.message, true); } finally {
    if (btn) btn.disabled = false;
    if (focused && document.activeElement === document.body) btn.focus({ preventScroll: true });
  }
};

// button: variant é primary, secondary, tertiary, link, danger ou plain (só ícone, com aria-label).
export function button(text, { variant = 'secondary', icon: name, small, class: extra = '', ...props } = {}) {
  return h('button', { type: 'button', ...props, class: `pf-v6-c-button pf-m-${variant} ${small ? 'pf-m-small' : ''} ${extra}` },
    name && h('span', { class: `pf-v6-c-button__icon ${text ? 'pf-m-start' : ''}` }, icon(name)),
    text && h('span', { class: 'pf-v6-c-button__text' }, text));
}
export const link = (text, ...parts) => h('a', { href: href(...parts) }, text);

// menu é o botão de três pontos das linhas e páginas. items: [{ text, onclick, danger }]
export function menu(label, items) {
  const id = newId();
  const list = h('div', { id, class: 'pf-v6-c-menu app-menu', popover: 'auto' }, h('div', { class: 'pf-v6-c-menu__content' },
    h('ul', { class: 'pf-v6-c-menu__list', role: 'menu' }, items.map((it) => h('li', { class: `pf-v6-c-menu__list-item ${it.danger ? 'pf-m-danger' : ''}`, role: 'none' },
      h('button', { class: 'pf-v6-c-menu__item', type: 'button', role: 'menuitem', onclick: (e) => { list.hidePopover(); it.onclick(e); } },
        h('span', { class: 'pf-v6-c-menu__item-main' }, h('span', { class: 'pf-v6-c-menu__item-text' }, it.text))))))));
  const btn = h('button', { class: 'pf-v6-c-menu-toggle pf-m-plain', type: 'button', 'aria-label': label, 'aria-haspopup': 'menu', 'aria-expanded': 'false', popovertarget: id },
    h('span', { class: 'pf-v6-c-menu-toggle__icon' }, icon('kebab')));
  list.addEventListener('toggle', (e) => {
    const open = e.newState === 'open';
    btn.setAttribute('aria-expanded', String(open));
    btn.classList.toggle('pf-m-expanded', open);
    if (!open) return;
    const r = btn.getBoundingClientRect();
    list.style.left = `${Math.max(8, r.right - list.offsetWidth)}px`;
    list.style.top = `${r.bottom + list.offsetHeight > innerHeight ? r.top - list.offsetHeight : r.bottom}px`;
    list.querySelector('button').focus();
  });
  list.addEventListener('keydown', (e) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[e.key];
    if (!step) return;
    e.preventDefault();
    const all = [...list.querySelectorAll('button')];
    all[(all.indexOf(document.activeElement) + step + all.length) % all.length].focus();
  });
  return h('span', {}, btn, list);
}

// dialog abre uma janela de confirmação ou formulário. fn pode lançar erro, que aparece nela.
// danger marca ações que apagam ou podem derrubar algo; wide dá espaço a um YAML; cancel é o texto do botão de desistir.
export function dialog(title, body, action, fn, { danger = false, wide = false, cancel = 'Cancelar' } = {}) {
  const d = $('dialog');
  d.classList.toggle('app-wide', wide);
  const error = h('div', { role: 'alert' });
  d.replaceChildren(h('form', {
    class: 'pf-v6-c-modal-box',
    onsubmit: async (ev) => {
      ev.preventDefault();
      const ok = ev.submitter;
      if (ok) ok.disabled = true;
      try { await fn(); d.close(); } catch (e) { error.replaceChildren(alert('danger', e.message)); } finally { if (ok) ok.disabled = false; }
    },
  },
  h('div', { class: 'pf-v6-c-modal-box__close' }, button('', { variant: 'plain', icon: 'close', 'aria-label': 'Fechar', onclick: () => d.close() })),
  h('header', { class: 'pf-v6-c-modal-box__header' }, h('div', { class: 'pf-v6-c-modal-box__header-main' },
    h('h1', { id: 'dialog-title', class: `pf-v6-c-modal-box__title ${danger ? 'pf-m-icon pf-m-warning' : ''}` },
      danger && h('span', { class: 'pf-v6-c-modal-box__title-icon' }, icon('warning')),
      h('span', { class: 'pf-v6-c-modal-box__title-text' }, title)))),
  h('div', { class: 'pf-v6-c-modal-box__body app-stack' }, body, error),
  h('footer', { class: 'pf-v6-c-modal-box__footer' },
    button(action, { variant: danger ? 'danger' : 'primary', type: 'submit' }),
    button(cancel, { variant: 'link', onclick: () => d.close() }))));
  notice(''); // um aviso antigo confundiria a pergunta
  if (d.open) return;
  const active = document.activeElement;
  const restore = rememberFocus($('main'), active === document.body ? trigger : active);
  // Ao fechar, o foco pode continuar em um botão da janela que já sumiu.
  d.addEventListener('close', () => { const now = document.activeElement; if (now === document.body || d.contains(now)) restore(); }, { once: true });
  d.showModal();
}

// ---------------------------------------------------------------- página

const section = (...children) => h('section', { class: 'pf-v6-c-page__main-section' }, h('div', { class: 'pf-v6-c-page__main-body app-stack' }, children));

// page monta a tela: título, texto de apoio, trilha de navegação, botões e conteúdo.
// breadcrumb: [[texto, ...partes do endereço], ...]; badge: sigla do recurso, como NP. O título recebe o foco
// quando a tela abre, para o leitor de tela anunciá-la e o teclado continuar dali.
export function page({ title, badge, description, breadcrumb, actions }, ...content) {
  return [
    breadcrumb && h('section', { class: 'pf-v6-c-page__main-breadcrumb' }, h('div', { class: 'pf-v6-c-page__main-body' },
      h('nav', { class: 'pf-v6-c-breadcrumb', 'aria-label': 'Trilha' }, h('ol', { class: 'pf-v6-c-breadcrumb__list', role: 'list' },
        [...breadcrumb, [title]].map(([text, ...to], i) => h('li', { class: 'pf-v6-c-breadcrumb__item', 'aria-current': !to.length && 'page' },
          i > 0 && h('span', { class: 'pf-v6-c-breadcrumb__item-divider' }, icon('chevron')),
          to.length ? h('a', { class: 'pf-v6-c-breadcrumb__link', href: href(...to) }, text) : text)))))),
    section(h('div', { class: 'app-heading' },
      h('div', {}, h('h1', { class: 'pf-v6-c-title pf-m-2xl', tabIndex: -1 }, badge && resourceBadge(badge), title), description && h('p', { class: 'app-subtle' }, description)),
      actions && h('div', { class: 'app-actions' }, actions))),
    section(content),
  ].filter(Boolean);
}

// card agrupa um assunto da página.
export const card = (title, { actions } = {}, ...body) => h('div', { class: 'pf-v6-c-card' },
  (title || actions) && h('div', { class: 'pf-v6-c-card__header' },
    actions && h('div', { class: 'pf-v6-c-card__actions pf-m-no-offset' }, actions),
    h('div', { class: 'pf-v6-c-card__header-main' }, h('div', { class: 'pf-v6-c-card__title' }, typeof title === 'string' ? h('h2', { class: 'pf-v6-c-card__title-text' }, title) : title))),
  h('div', { class: 'pf-v6-c-card__body app-stack' }, body));

// tabs alterna visões dentro da página. items: [[chave, texto], ...]
export const tabs = (label, items, current, onselect) => h('div', { class: 'pf-v6-c-tabs' },
  h('ul', { class: 'pf-v6-c-tabs__list', role: 'tablist', 'aria-label': label }, items.map(([key, text]) => h('li', { class: `pf-v6-c-tabs__item ${key === current ? 'pf-m-current' : ''}`, role: 'presentation' },
    h('button', { type: 'button', class: 'pf-v6-c-tabs__link', role: 'tab', 'aria-selected': String(key === current), onclick: () => onselect(key) }, h('span', { class: 'pf-v6-c-tabs__item-text' }, text))))));

export const emptyState = (title, body, ...actions) => h('div', { class: 'pf-v6-c-empty-state' }, h('div', { class: 'pf-v6-c-empty-state__content' },
  h('div', { class: 'pf-v6-c-empty-state__header' },
    h('div', { class: 'pf-v6-c-empty-state__icon' }, icon('cubes')),
    h('div', { class: 'pf-v6-c-empty-state__title' }, h('h2', { class: 'pf-v6-c-empty-state__title-text' }, title))),
  body && h('div', { class: 'pf-v6-c-empty-state__body' }, body),
  actions.length > 0 && h('div', { class: 'pf-v6-c-empty-state__footer' }, h('div', { class: 'pf-v6-c-empty-state__actions' }, actions))));

// errorState ocupa a tela que não carregou: diz o motivo e oferece tentar de novo.
export function errorState(error, retry) {
  const expired = error.status === 401;
  const el = emptyState(expired ? 'Sua sessão terminou' : 'Não foi possível carregar esta tela', expired ? 'Recarregue a página para entrar de novo.' : error.message,
    expired ? button('Recarregar a página', { variant: 'primary', onclick: () => location.reload() }) : button('Tentar de novo', { variant: 'primary', onclick: retry }));
  el.classList.add('pf-m-danger');
  el.setAttribute('role', 'alert');
  el.querySelector('.pf-v6-c-empty-state__icon').replaceChildren(icon('danger'));
  return el;
}

// details lista pares [nome, valor], em colunas quando há espaço.
export const details = (pairs) => h('dl', { class: 'pf-v6-c-description-list app-details' }, pairs.map(([k, v]) => h('div', { class: 'pf-v6-c-description-list__group' },
  h('dt', { class: 'pf-v6-c-description-list__term' }, h('span', { class: 'pf-v6-c-description-list__text' }, k)),
  h('dd', { class: 'pf-v6-c-description-list__description' }, h('div', { class: 'pf-v6-c-description-list__text' }, v)))));

// yamlView mostra YAML com cores e botão de copiar. O texto muda com .show(texto).
export function yamlView(text = '', label = 'YAML') {
  const code = h('code', { class: 'pf-v6-c-code-block__code' });
  const el = h('div', { class: 'pf-v6-c-code-block app-yaml' },
    h('div', { class: 'pf-v6-c-code-block__header' }, h('div', { class: 'pf-v6-c-code-block__actions' }, h('div', { class: 'pf-v6-c-code-block__actions-item' },
      button('', { variant: 'plain', icon: 'copy', 'aria-label': 'Copiar', onclick: run(async () => { await navigator.clipboard.writeText(code.textContent); notice('Copiado.'); }) })))),
    h('div', { class: 'pf-v6-c-code-block__content' }, h('pre', { class: 'pf-v6-c-code-block__pre', tabIndex: 0, 'aria-label': label }, code)));
  el.show = (t) => code.replaceChildren(...t.trimEnd().split('\n').flatMap((line, i) => {
    const m = /^(\s*(?:- )*)([\w./-]+:)(?=\s|$)(.*)$/.exec(line);
    return [i ? '\n' : '', ...(m ? [m[1], h('span', { class: 'app-yaml-key' }, m[2]), h('span', { class: 'app-yaml-value' }, m[3])] : [line])];
  }));
  el.show(text);
  return el;
}

// ---------------------------------------------------------------- etiquetas

const COLORS = { success: 'success', warning: 'warning', danger: 'danger', info: 'info' };
// label é a etiqueta de situação. kind: success, warning, danger, info ou vazio (neutra).
export const label = (kind, text, title) => h('span', { class: `pf-v6-c-label pf-m-compact pf-m-filled ${COLORS[kind] ? `pf-m-${kind}` : ''}`, title },
  h('span', { class: 'pf-v6-c-label__content' }, COLORS[kind] && h('span', { class: 'pf-v6-c-label__icon' }, icon(kind)), h('span', { class: 'pf-v6-c-label__text' }, text)));
// removable é uma etiqueta com botão de retirar.
export const removable = (text, name, onremove) => h('span', { class: 'pf-v6-c-label pf-m-compact pf-m-outline' },
  h('span', { class: 'pf-v6-c-label__content' }, h('span', { class: 'pf-v6-c-label__text' }, text)),
  h('span', { class: 'pf-v6-c-label__actions' }, button('', { variant: 'plain', icon: 'close', class: 'pf-m-no-padding', 'aria-label': name, onclick: onremove })));
export const labels = (...items) => h('div', { class: 'app-labels' }, items);

const RESOURCES = { NS: 'Namespace', NP: 'NetworkPolicy', NPP: 'NetworkPolicyProfile', S: 'Service', N: 'Node', P: 'Pod', U: 'User', D: 'Deployment', SS: 'StatefulSet', DS: 'DaemonSet', DC: 'DeploymentConfig', RS: 'ReplicaSet', J: 'Job', CJ: 'CronJob' };
const resourceBadge = (kind) => h('span', { class: `app-badge app-badge-${kind}`, title: RESOURCES[kind] }, kind);
// resource mostra a sigla do recurso, como no console, seguida do nome (texto ou link).
export const resource = (kind, name) => h('span', { class: 'app-resource' }, resourceBadge(kind), name);

// ---------------------------------------------------------------- tabela

export const toolbar = (...items) => h('div', { class: 'pf-v6-c-toolbar' }, h('div', { class: 'pf-v6-c-toolbar__content' }, h('div', { class: 'pf-v6-c-toolbar__content-section' },
  items.flat().filter(Boolean).map((i) => h('div', { class: 'pf-v6-c-toolbar__item' }, i)))));

// search é o campo de filtro; oninput recebe o texto em minúsculas.
export const search = (text, oninput, value = '') => h('div', { class: 'pf-v6-c-text-input-group app-search' }, h('div', { class: 'pf-v6-c-text-input-group__main pf-m-icon' },
  h('span', { class: 'pf-v6-c-text-input-group__text' }, h('span', { class: 'pf-v6-c-text-input-group__icon' }, icon('search')),
    h('input', { class: 'pf-v6-c-text-input-group__text-input', type: 'search', placeholder: text, 'aria-label': text, value, oninput: (e) => oninput(e.target.value.trim().toLowerCase()) }))));

// table desenha items() com row(item) => [células]. Uma coluna é um texto ou
// { title, sort: (item) => valor, narrow }. empty pode ser uma função.
// Para refazer as linhas, chame .draw(), que mantém o foco.
export function table({ label: name, columns, items, row, empty = 'Nenhum item encontrado.' }) {
  const cols = columns.map((c) => (typeof c === 'string' ? { title: c } : c));
  const sort = { by: -1, desc: false };
  const heads = cols.map((c, i) => h('th', { class: `pf-v6-c-table__th ${c.sort ? 'pf-v6-c-table__sort' : ''} ${c.narrow ? 'pf-m-fit-content' : ''}`, scope: 'col' },
    c.sort ? h('button', { class: 'pf-v6-c-table__button', type: 'button', onclick: () => { sort.desc = sort.by === i && !sort.desc; sort.by = i; draw(); } },
      h('span', { class: 'pf-v6-c-table__button-content' }, h('span', { class: 'pf-v6-c-table__text' }, c.title), h('span', { class: 'pf-v6-c-table__sort-indicator' }, icon('sort'))))
      : c.title || h('span', { class: 'pf-v6-screen-reader' }, c.hidden ?? 'Ações')));
  const body = h('tbody', { class: 'pf-v6-c-table__tbody', role: 'rowgroup' });
  const el = h('div', { class: 'app-table' }, h('table', { class: 'pf-v6-c-table pf-m-compact pf-m-grid-md', role: 'grid', 'aria-label': name },
    h('thead', { class: 'pf-v6-c-table__thead' }, h('tr', { class: 'pf-v6-c-table__tr' }, heads)), body));
  function draw() {
    const list = [...items()];
    const key = cols[sort.by]?.sort;
    if (key) list.sort((a, b) => { const [x, y] = [key(a), key(b)]; return (typeof x === 'number' && typeof y === 'number' ? x - y : String(x).localeCompare(String(y), 'pt-BR', { numeric: true })) * (sort.desc ? -1 : 1); });
    heads.forEach((th, i) => {
      if (!cols[i].sort) return;
      th.classList.toggle('pf-m-selected', i === sort.by);
      th.classList.toggle('app-desc', i === sort.by && sort.desc);
      th.setAttribute('aria-sort', i !== sort.by ? 'none' : sort.desc ? 'descending' : 'ascending');
    });
    keepFocus(body, () => body.replaceChildren(...(list.length ? list.map((it) => h('tr', { class: 'pf-v6-c-table__tr' }, row(it).map((cell, i) => h('td', { class: 'pf-v6-c-table__td', 'data-label': cols[i]?.title || null }, cell))))
      : [h('tr', { class: 'pf-v6-c-table__tr' }, h('td', { class: 'pf-v6-c-table__td app-empty', colSpan: cols.length }, typeof empty === 'function' ? empty() : empty))])));
  }
  el.draw = draw;
  draw();
  return el;
}

// ---------------------------------------------------------------- formulário

// control dá a aparência do console a um input, select ou textarea criado com h().
export function control(el) {
  const select = el.tagName === 'SELECT';
  return h('span', { class: `pf-v6-c-form-control ${el.disabled ? 'pf-m-disabled' : ''} ${el.tagName === 'TEXTAREA' ? 'pf-m-textarea' : ''}` }, el,
    select && h('span', { class: 'pf-v6-c-form-control__utilities' }, h('span', { class: 'pf-v6-c-form-control__toggle-icon' }, icon('select'))));
}
export function field(text, input, help) {
  input.id ||= newId();
  const helpId = help && `${input.id}-ajuda`;
  if (helpId) input.setAttribute('aria-describedby', helpId);
  return h('div', { class: 'pf-v6-c-form__group' },
    h('div', { class: 'pf-v6-c-form__group-label' }, h('label', { class: 'pf-v6-c-form__label', htmlFor: input.id }, h('span', { class: 'pf-v6-c-form__label-text' }, text),
      input.required && [' ', h('span', { class: 'pf-v6-c-form__label-required', 'aria-hidden': 'true' }, '*')])),
    h('div', { class: 'pf-v6-c-form__group-control' }, control(input),
      help && h('div', { class: 'pf-v6-c-form__helper-text' }, h('div', { class: 'pf-v6-c-helper-text', id: helpId }, h('div', { class: 'pf-v6-c-helper-text__item' }, h('span', { class: 'pf-v6-c-helper-text__item-text' }, help))))));
}
// check é a caixa de seleção com texto. props vão para o input.
export function check(text, props = {}) {
  const id = newId();
  return h('div', { class: `pf-v6-c-check ${text ? '' : 'pf-m-standalone'}` }, h('input', { class: 'pf-v6-c-check__input', type: 'checkbox', id, ...props }), text && h('label', { class: 'pf-v6-c-check__label', htmlFor: id }, text));
}
// switcher liga e desliga algo na hora, sem botão de salvar. hideText deixa o texto só para leitores de tela.
export const switcher = (text, { hideText, ...props } = {}) => h('label', { class: 'pf-v6-c-switch' },
  h('input', { class: 'pf-v6-c-switch__input', type: 'checkbox', role: 'switch', 'aria-label': text, ...props }),
  h('span', { class: 'pf-v6-c-switch__toggle' }), !hideText && h('span', { class: 'pf-v6-c-switch__label', 'aria-hidden': 'true' }, text));
// form empilha campos. Use dentro de card ou dialog; não envia nada sozinho.
export const form = (...children) => h('div', { class: 'pf-v6-c-form' }, children);
export const columns = (...children) => h('div', { class: 'app-columns' }, children);
// footer prende os botões de salvar e cancelar ao pé da página.
export const footer = (...buttons) => h('div', { class: 'app-footer' }, buttons);
export const datalist = (id, items) => h('datalist', { id }, items.map((v) => h('option', { value: v })));
