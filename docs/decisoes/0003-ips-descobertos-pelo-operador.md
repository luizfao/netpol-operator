# 0003: O operador descobre os IPs do cluster

2026-12-25. Aceita.

## Contexto

Liberar a saída para fora do cluster sem abrir o acesso a outros namespaces e à API exige listar as redes de pods, de Services e dos nós. Esses valores mudam em cada cluster.

O ponto de partida foram as policies e os scripts de [eap-hardening](https://github.com/luizfao/eap-hardening/tree/openshift/openshift/network-policy). Neles, `descobre_ips.sh` calcula os valores e uma pessoa os cola no YAML, uma vez por cluster. Um nó novo ou um VIP trocado exige repetir o processo.

## Decisão

O perfil declara a intenção em `clusterEgress` (`ExternalNetworks`, `Routes`, `APIServer`), e o operador calcula os IPs com a lógica daquele script.

- Se a rede de pods não for encontrada, ou se a leitura ou o DNS falharem, o operador não calcula a regra e mantém o que já estava aplicado.
- `additionalCIDRs` cobre o que não é visível de dentro do cluster, como o IP público da API.
- Para destinos dentro do cluster, a interface usa os labels e a porta do pod, não o ClusterIP. O OVN-Kubernetes avalia a policy depois de traduzir o ClusterIP.

## Consequências

- O mesmo YAML serve em qualquer cluster e pode ficar no Git.
- A policy resultante não está no YAML. A interface e o status mostram o que foi gerado.
- As regras calculadas cobrem só IPv4.
- O operador precisa ler nós, Services e a configuração de rede do cluster.
