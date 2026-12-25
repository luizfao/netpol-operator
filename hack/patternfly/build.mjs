// Monta internal/ui/static/vendor/patternfly-<versão> com a parte do PatternFly que a interface usa.
// Só é preciso rodar para trocar a versão ou incluir um componente: make patternfly
import { cpSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import postcss from 'postcss';

const COMPONENTS = [
  'Alert/alert', 'Alert/alert-group', 'Backdrop/backdrop', 'Breadcrumb/breadcrumb', 'Button/button', 'Card/card', 'Check/check',
  'CodeBlock/code-block', 'Content/content', 'DescriptionList/description-list', 'Divider/divider', 'EmptyState/empty-state',
  'Form/form', 'FormControl/form-control', 'HelperText/helper-text', 'Label/label', 'Label/label-group', 'List/list',
  'Masthead/masthead', 'Menu/menu', 'MenuToggle/menu-toggle', 'ModalBox/modal-box', 'Nav/nav', 'Page/page', 'Pagination/pagination',
  'Progress/progress', 'Radio/radio', 'SkipToContent/skip-to-content', 'Spinner/spinner', 'Switch/switch', 'Table/table',
  'Table/table-grid', 'Tabs/tabs', 'TextInputGroup/text-input-group', 'Title/title', 'ToggleGroup/toggle-group', 'Toolbar/toolbar',
];
const FONTS = ['RedHatText/RedHatTextVF', 'RedHatDisplay/RedHatDisplayVF', 'RedHatMono/RedHatMonoVF'];

const here = dirname(fileURLToPath(import.meta.url));
const pkg = join(here, 'node_modules/@patternfly/patternfly');
const { version } = JSON.parse(readFileSync(join(pkg, 'package.json')));
const vendor = join(here, '../../internal/ui/static/vendor');
const out = join(vendor, `patternfly-${version}`);

const root = postcss.parse([
  'patternfly-base.css',
  ...COMPONENTS.map((c) => `components/${c}.css`),
].map((f) => readFileSync(join(pkg, f), 'utf8')).join('\n'));

// Ficam de fora os temas que a interface não oferece, os ícones em fonte, o espelhamento para idiomas da
// direita para a esquerda e os modificadores por largura de tela (pf-m-...-on-md), que são a maior parte do arquivo.
const UNUSED = /pf-v6-theme-(?!dark)|\.pf-v6-m-dir-rtl|\[dir=rtl\]|\.fa[srb]?\b|\.pf-v6-pficon|-on-(sm|md|lg|xl|2xl)\b/;
root.walkRules((r) => {
  if (r.parent.type === 'atrule' && /keyframes$/.test(r.parent.name)) return;
  const keep = r.selectors.filter((s) => !UNUSED.test(s.replace(/:not\([^)]*\)/g, '')));
  if (!keep.length) r.remove(); else if (keep.length < r.selectors.length) r.selectors = keep;
});
root.walkAtRules('font-face', (r) => {
  const src = r.nodes.find((d) => d.prop === 'src');
  const font = FONTS.find((f) => src?.value.includes(`${f}.woff2`));
  if (!font) return r.remove();
  src.value = `url("${font.split('/')[1]}.woff2") format("woff2")`;
});
root.walkComments((c) => c.remove());

// Remove variáveis que ninguém lê, até não sobrar nenhuma.
for (let removed = 1; removed;) {
  removed = 0;
  const css = root.toString() + readFileSync(join(here, '../../internal/ui/static/app.css'), 'utf8');
  const used = new Set([...css.matchAll(/var\(\s*(--[\w-]+)/g)].map((m) => m[1]));
  root.walkDecls(/^--/, (d) => { if (!used.has(d.prop)) { d.remove(); removed++; } });
}
for (let removed = 1; removed;) {
  removed = 0;
  root.walk((n) => { if (n.nodes?.length === 0) { n.remove(); removed++; } });
}
root.walk((n) => {
  n.raws.before = ''; if (n.nodes) n.raws.after = '';
  if (n.type === 'decl') n.raws.between = ':'; else n.raws.between = '';
  if (n.type === 'rule') n.selector = n.selectors.join(',');
});

for (const d of readdirSync(vendor, { withFileTypes: true, recursive: false })) if (d.name.startsWith('patternfly-')) rmSync(join(vendor, d.name), { recursive: true });
mkdirSync(out, { recursive: true });
writeFileSync(join(out, 'patternfly.css'), `/* PatternFly ${version}, licença MIT, https://www.patternfly.org. Gerado por hack/patternfly/build.mjs; não editar. */\n${root}\n`);
for (const f of FONTS) cpSync(join(pkg, `assets/fonts/${f}.woff2`), join(out, `${f.split('/')[1]}.woff2`));
