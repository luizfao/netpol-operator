# 0016: Medir a efetividade pelo log do OVN e pelo estado do cluster

2026-12-26. Aceita.

## Contexto

Quem adota o operador precisa mostrar o que ele trouxe: quanto da rede ficou protegida, o que foi bloqueado e quantas alterações indevidas foram desfeitas. O Kubernetes não registra bloqueios. No OpenShift, o OVN-Kubernetes registra, por namespace, quando ele tem a anotação `k8s.ovn.org/acl-logging`.

A [decisão 0008](0008-namespaces-no-perfil.md) deixou os namespaces das aplicações intocados. O log não tem outra forma de ser ligado.

## Decisão

- Um painel mostra a cobertura, os bloqueios, as alterações desfeitas, os testes e as policies mantidas.
- Uma chave por namespace põe e tira a anotação do OVN. Só ela é alterada, só a pedido de alguém, e fica na auditoria. Aplicar um perfil continua sem tocar no namespace.
- Os bloqueios são lidos dos logs do container `ovn-acl-logging`, pela API do Kubernetes.
- Os registros ficam em memória, por 24 horas. Só a primeira medição da cobertura vai para o volume.
- Vê o painel quem pode alterar as NetworkPolicies do namespace, a mesma regra da descoberta de tráfego.

## Alternativas

- **Ler o arquivo em cada nó** (`oc adm node-logs` ou um DaemonSet): exige acesso aos nós, muito mais poder do que ler os logs de um namespace.
- **Receber o log por syslog**: exige mudar a configuração de rede do cluster e abrir uma porta sem autenticação.
- **Network Observability**: mostra os descartes, mas exige outro operador e recursos adicionais nos nós.
- **Gravar os bloqueios no volume**: quem precisa de histórico longo já tem um coletor de logs, e o volume cresceria com o tráfego.

## Consequências

- O operador passa a poder alterar namespaces. O RBAC não limita isso a uma anotação, então uma ValidatingAdmissionPolicy o faz.
- O número de bloqueios é aproximado: o OVN limita os registros por segundo em cada nó.
- O nome do container e o formato do log são detalhes do OpenShift e podem mudar. Se isso acontecer, o painel avisa ou fica sem registros, e as policies não são afetadas.
