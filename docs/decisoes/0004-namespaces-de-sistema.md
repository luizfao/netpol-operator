# 0004: Namespaces de sistema exigem liberação explícita

2026-12-25. Aceita.

## Contexto

O operador deve cobrir também os namespaces da plataforma. Neles, uma policy errada pode derrubar DNS, rotas ou monitoramento do cluster inteiro, e uma lista ou um prefixo é fácil de aplicar por engano, em lote.

## Decisão

Em `default`, `openshift`, `openshift-*`, `kube-*` e no namespace do operador, são necessárias duas ações: escolher o namespace no perfil e incluí-lo em `spec.allowedSystemNamespaces`. Sem a segunda, o operador não cria nada e informa `Blocked`.

O modo `DryRun` permite conferir o resultado antes.

## Consequências

- Um prefixo amplo, como `*`, não atinge a plataforma.
- Liberar `openshift-*` por prefixo é possível e anula boa parte da proteção.
- O operador não julga se a policy é segura para aquele componente. Essa análise continua com o administrador.
