# 0002: Perfil de cluster, ativado por anotação

2026-12-25. Substituída em parte pela [0008](0008-namespaces-no-perfil.md): a anotação deixou de ser a forma principal de ativar um perfil. O restante continua valendo.

## Contexto

Um mesmo conjunto de policies vale para vários namespaces, e o administrador precisa ligar e desligar isso por namespace.

## Decisão

- O perfil, `NetworkPolicyProfile`, é um recurso de cluster. Por padrão, só administradores o alteram.
- O namespace ativa o perfil com `netpol.luizfao.github.io/profile=<perfil>`. A chave e o valor podem ser trocados no perfil, e a anotação aceita vários perfis separados por vírgula.
- O domínio da API e da anotação é `netpol.luizfao.github.io`, que o autor controla, como pede a convenção do Kubernetes. Um nome curto como `netpol.io` poderia colidir com outro projeto.
- As policies usam o formato de NetworkPolicy do Kubernetes, sem uma linguagem própria.
- Cada policy tem o perfil como dono (`ownerReference`) e se chama `<perfil>.<policy>`. Como o nome da policy não aceita ponto, perfis diferentes nunca geram o mesmo nome.

## Consequências

- Quem conhece NetworkPolicy já sabe escrever um perfil.
- Excluir o perfil remove as policies mesmo com o operador parado, porque quem limpa é o garbage collector do Kubernetes. Os namespaces voltam a ficar abertos.
- Uma anotação com nome errado não gera erro no namespace.
