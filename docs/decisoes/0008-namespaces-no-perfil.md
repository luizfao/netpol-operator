# 0008: O perfil lista os namespaces em que vale

2026-12-25. Aceita. Substitui em parte a [0002](0002-perfil-e-anotacao.md).

## Contexto

Na 0002, um namespace ativava o perfil por anotação. Isso obrigava o administrador de rede a mexer nos namespaces das aplicações, que muitas vezes são de outro time ou vêm de GitOps. Também espalhava pelo cluster a resposta a "onde este perfil vale?".

## Decisão

O perfil lista os namespaces em `spec.namespaces`, por nome exato ou padrão com `*` em qualquer posição, como `app-*-xyz`. Policies e escopo ficam no mesmo objeto.

A anotação continua disponível, desligada por padrão. Quem quiser usá-la inclui `spec.annotation` no perfil.

## Consequências

- O operador só lê os namespaces. A permissão de alterá-los saiu da conta dele e do papel `netpol-operator-admin`.
- O perfil inteiro, com escopo, pode ficar no Git.
- Um nome errado aparece no status como `NotFound`.
- Não há seleção por label. Foi avaliada e deixada de fora: a lista com padrões atende, e labels voltariam a depender de alterações nos namespaces.
