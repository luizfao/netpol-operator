# 0007: Validar tudo antes de alterar um namespace

2026-12-25. Aceita.

## Contexto

Um perfil costuma ter uma policy que bloqueia e outras que liberam. Se o bloqueio for criado e uma liberação for recusada pela API, as aplicações ficam sem rede.

## Decisão

Em cada namespace, o operador envia todas as mudanças em dry-run ao kube-apiserver. Se alguma for recusada, ou se já existir uma policy de outra origem com o mesmo nome, nada é alterado ali e o status explica o motivo. As remoções ficam por último.

## Consequências

- Um erro no perfil não derruba aplicações que estavam funcionando.
- Cada mudança custa duas chamadas à API.
- Não é uma transação: se a API cair no meio da gravação, o operador completa na tentativa seguinte.
