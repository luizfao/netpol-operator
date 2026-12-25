# 0010: Visual do console do OpenShift, com o CSS do PatternFly

2026-12-25. Aceita.

## Contexto

Luiz pediu que a interface ofereça uma experiência similar à do OpenShift. O console é feito com PatternFly, a biblioteca visual da Red Hat, de código aberto (MIT).

## Decisão

- Usar o CSS e as fontes do PatternFly 6, a mesma geração do console desde o OpenShift 4.19, copiados para dentro do binário. As páginas continuam em JavaScript puro, sem React.
- Repetir a organização do console: menu lateral com seções, trilha de navegação, tabelas com ordenação, menu de ações por linha, siglas coloridas de recurso e botões no pé do formulário.
- Cada tela tem endereço próprio, então dá para guardar o link e usar o botão de voltar.
- Reunir as peças visuais em `ui.js`, para telas novas saírem iguais às existentes ([guia](../interface.md)).

## Alternativas

- **Imitar as cores com CSS próprio**: menor, mas se afastaria do console a cada versão.
- **Plugin do console**: integração completa. Continua descartado pelos motivos da [0006](0006-interface-no-operador.md).
- **Carregar o PatternFly da internet**: não funciona em cluster sem saída externa e abriria a política de segurança da página.

## Consequências

- O binário cresce cerca de 0,9 MB. O navegador baixa esses arquivos uma vez por versão.
- Em consoles anteriores ao 4.19, que usam o PatternFly 5, o visual fica parecido, mas não igual.
- Atualizar o PatternFly passa a ser tarefa do projeto (`make patternfly`).
