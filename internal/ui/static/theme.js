// Segue o tema claro ou escuro do sistema. Roda antes da página aparecer, para não piscar.
const dark = matchMedia('(prefers-color-scheme: dark)');
const apply = () => document.documentElement.classList.toggle('pf-v6-theme-dark', dark.matches);
dark.addEventListener('change', apply);
apply();
