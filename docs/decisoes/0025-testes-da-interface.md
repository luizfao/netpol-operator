# 0025: Testar a interface no navegador, com a API de verdade

2027-01-01. Aceita.

## Contexto

A interface não tem etapa de build nem framework, e só a API dela tinha testes automáticos. Seleção, foco do teclado e avisos de saída só aparecem em um navegador, e eram conferidos à mão a cada versão.

## Decisão

- Os testes ficam em `test/ui` e usam o Playwright com o Chromium. O axe confere a acessibilidade.
- Eles rodam contra o servidor da interface do operador, com a mesma CSP, e um cliente do Kubernetes em memória no lugar do cluster.
- O Playwright e o axe são dependências só dos testes, com versão fixa. Não entram na imagem do operador, que continua sem Node.js.
- No GitHub, rodam no job **Interface**, em cada pull request.

## Alternativas

- **Respostas da API gravadas em arquivos**: mais simples, mas envelheceriam sem ninguém notar quando a API mudasse.
- **kube-apiserver de verdade, como nos testes em Go**: cobriria a validação do CRD e as permissões, que os testes em Go já cobrem, e deixaria cada teste mais lento.
- **DOM simulado, sem navegador**: não testa foco, janelas nem a CSP.

## Consequências

- Quem muda a interface precisa de Node.js e do Chromium para rodar os testes. O resto do projeto continua só com Go.
- O controlador não roda nesses testes. O caminho completo, do clique à policy no cluster, continua conferido no OpenShift.
