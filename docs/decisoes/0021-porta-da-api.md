# 0021: Fechar a porta da API em qualquer IP externo

2026-12-27. Aceita. Completa a [0003](0003-ips-descobertos-pelo-operador.md).

## Contexto

No teste em um OpenShift 4.20, o endereço público da API não aparecia para o operador. O DNS do cluster resolve o nome da API para o VIP interno, e nenhum recurso do cluster traz o IP público. Era preciso informá-lo em `additionalCIDRs`, em cada cluster. Luiz pediu que isso não dependa de um passo manual, que pode ser esquecido.

## Decisão

`ExternalNetworks` libera todas as portas TCP, menos as da API: a dos endpoints e as que aparecem em `apiServerURL` e `apiServerInternalURI`. Vale para qualquer IP, então não é preciso conhecer o público.

Alternativa descartada: perguntar o nome da API a um DNS público. Exigiria acesso à internet, revelaria o nome do cluster a terceiros e, se a consulta falhasse, deixaria o acesso aberto.

## Consequências

- Uma aplicação que use a API de outro cluster precisa de um `ipBlock` com o IP e a porta dela.
- Com portas na regra, o ICMP para fora deixa de passar. NetworkPolicy não tem como liberá-lo junto.
- Se a API for publicada na 443, a porta não pode ser fechada. O operador avisa, e o IP público vai em `additionalCIDRs`.
- Para restringir também as rotas, informe o IP público delas em `additionalCIDRs`.
