# 0013: O tráfego vem do Network Observability

2026-12-25. Aceita.

## Contexto

Fechar um namespace que já está em uso exige saber com quem as aplicações falam. O operador precisa de uma fonte que mostre IPs, portas e nomes DNS, e nenhum pod comum enxerga o tráfego dos outros.

## Decisão

- A fonte é o Network Observability, o operador da Red Hat que registra conexões com eBPF. Ele envia os fluxos ao nosso operador como logs do OpenTelemetry, por HTTPS com token.
- A função é opcional. Sem `config/discovery`, o operador não abre a porta nem recebe permissão sobre pods.
- Ver e controlar uma coleta exige o mesmo acesso que alterar NetworkPolicies no namespace, porque o tráfego revela com quem as aplicações falam.
- A exportação só gera o perfil, em simulação. Quem aplica é uma pessoa, depois de revisar.
- Conexões TCP sem resposta vêm desmarcadas. Uma tentativa recusada pode ser uma varredura, e exportá-la abriria o que hoje está fechado.
- As coletas ficam em memória, ou em `/data/discovery` quando há `--data-dir`.

## Alternativas

- **Exportação IPFIX do OVN-Kubernetes**: já vem no OpenShift, mas não traz nomes DNS e altera a configuração de rede do cluster inteiro. Registrar todos os pacotes deixou clusters 4.11 instáveis ([bug 2104957](https://bugzilla.redhat.com/show_bug.cgi?id=2104957)).
- **Agente próprio com eBPF**: traria os nomes completos e dispensaria outro produto. Em troca, o nosso operador teria pods privilegiados em todos os nós.

## Consequências

- O exportador descarta registros quando recebe o cluster inteiro. O `FlowCollector` precisa de um filtro com os namespaces em coleta, que hoje é mantido à mão.
- Usar a descoberta exige instalar o Network Observability, que consome CPU e memória em cada nó.
- O agente informa a pergunta de DNS, não a resposta, e corta nomes com mais de 30 caracteres. O operador resolve os nomes de novo para ligá-los aos IPs vistos, e os que não resolvem aparecem à parte.
- URIs ficam de fora: a fonte não as vê. As de entrada podem vir, no futuro, do log de acesso do router. As de chamadas HTTPS para fora do cluster são cifradas.
- NetworkPolicy não expressa ICMP nem nomes DNS. Destinos externos saem por IP, com aviso.
