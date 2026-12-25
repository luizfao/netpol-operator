# 0006: Interface embutida, com o RBAC de quem a usa

2026-12-25. Aceita.

## Contexto

A interface precisa ler o cluster inteiro para sugerir destinos e gravar perfis e anotações. Ela não pode virar um atalho para quem não tem essas permissões.

## Decisão

- A interface roda no mesmo processo do operador e escuta só em loopback. O oauth-proxy, no mesmo pod, faz o login do OpenShift.
- Cada requisição traz o token do usuário. O servidor valida o token na API (TokenReview) e consulta o RBAC dele (SubjectAccessReview) antes de cada ação. Cabeçalhos com nome de usuário são ignorados.
- As páginas são HTML, CSS e JavaScript puros, embutidos no binário.

## Alternativas

- **Plugin do console do OpenShift**: ficaria integrado ao console, mas exige React, build próprio e acompanhar as versões do console. A API do servidor já aceita o token do usuário, então a troca é possível depois.
- **Agir com o token do usuário**: dispensaria a consulta de RBAC, mas o token que o oauth-proxy obtém com uma ServiceAccount tem escopo limitado e não consegue gravar.

## Consequências

- Uma imagem só para instalar e atualizar.
- A conta do operador é poderosa, e a segurança da interface depende dessas consultas. Os testes cobrem cada rota com um usuário sem permissão.
- Clusters com login externo (OIDC), sem o OAuth do OpenShift, precisam de outro proxy.
