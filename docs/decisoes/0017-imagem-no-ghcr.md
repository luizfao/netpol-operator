# 0017: Imagem publicada no ghcr.io

2026-12-26. Aceita.

## Contexto

Para instalar, era preciso gerar a imagem, ter Go e manter um registry próprio. Isso afasta quem só quer experimentar o operador, e cada pessoa acaba com uma imagem diferente.

## Decisão

- Cada tag `vX.Y.Z` publica `ghcr.io/luizfao/netpol-operator:vX.Y.Z`, pelo workflow [image.yml](../../.github/workflows/image.yml). Um commit ou pull request nunca publica.
- O workflow usa o token temporário do próprio GitHub, com permissão de escrita só em packages. Não há senha de registry guardada.
- O workflow chama o `docker` direto, sem actions de terceiros além do checkout: cada uma seria mais código com acesso ao token.
- Não há tag `latest`: uma ferramenta de segurança não deve mudar de versão sem alguém decidir.
- A instalação usa o kustomize embutido no `oc` e os manifestos já gerados em `config/`, sem Go.
- Os testes rodam em pull requests e na `main`, e não mais em todo push de branch, que os executava em dobro. Em um repositório privado, isso consome a cota gratuita do GitHub Actions.

## Consequências

- Criar tags no repositório passa a ser uma permissão restrita a quem publica versões.
- Em produção, fixe o digest, mostrado no resumo do workflow.
- Só há imagem para `amd64`.
- Quem muda `api/` ou os marcadores `+kubebuilder` precisa rodar `make manifests` antes de instalar.
