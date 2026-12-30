# Teste com aplicações reais

Aplicações públicas, que conversam entre si, com bancos e com a internet, foram protegidas só com o que a [descoberta de tráfego](descoberta.md) gerou. Depois, o mesmo uso normal e os mesmos ataques foram repetidos.

![Animação em oito cenas: as aplicações em uso normal; 26 de 27 ataques chegam ao destino sem policies; o operador observa por 1 hora, gera cinco perfis certos e os aplica em 1,5 segundo; o uso normal continua com 9 de 9 verificações; 26 de 27 ataques são bloqueados; tudo volta a funcionar após reiniciar as aplicações.](imagens/teste-aplicacoes-reais.svg)

## O que foi testado

O teste é de 29/12/2026, no OpenShift 4.20.49 com OVN-Kubernetes e Network Observability 2.0.1, com a 0.6.2-rc.2, uma versão de teste que não foi publicada. As mudanças dela saíram na 0.7.0, com que o teste foi [repetido](#repetição-com-a-070) no dia seguinte.

| Namespace | Aplicação | Usa |
|---|---|---|
| loja | [Online Boutique](https://github.com/GoogleCloudPlatform/microservices-demo), 11 serviços | Redis e o estoque, pela rota |
| estoque | [podinfo](https://github.com/stefanprodan/podinfo) | Data Grid, os livros, pela rota, e a internet |
| livraria | [Bookinfo](https://istio.io/latest/docs/examples/bookinfo/), página e avaliações | Os livros, pela rota |
| livros | Bookinfo, detalhes e notas | A internet |

Um quinto namespace, só de verificação, também recebeu um perfil.

## Resultados

| Verificação | Resultado |
|---|---|
| Perfis gerados, comparados com o que o código das aplicações usa | 5 de 5 certos |
| Aplicar os cinco perfis | 1,5 segundo |
| Uso normal a cada 5 minutos, por 1 hora | 9 de 9 em todas as 13 rodadas |
| Reiniciar as 20 implantações | prontas em 43 segundos, 9 de 9 |
| Ataques que deviam parar | 26 de 27 bloqueados |

| Ataques | Sem policies | Com policies |
|---|---|---|
| De outro namespace, sem passar pela rota | 5 de 5 chegam | 5 bloqueados |
| Dentro da loja: de um serviço invadido ou de um pod estranho, a outros serviços e ao Redis | 6 de 6 chegam | 6 bloqueados |
| De uma aplicação para outra, ou para o banco dela | 4 de 4 chegam | 4 bloqueados |
| À plataforma: API, nó, registro de imagens e console | 5 de 5 chegam | 5 bloqueados |
| Aos metadados da nuvem | recusado | recusado |
| Para a internet, a destinos que a aplicação não usa | 6 de 6 chegam | 6 bloqueados |

O acesso aos metadados da nuvem é recusado com ou sem policies nesse cluster, então não mede a proteção.

## Repetição com a 0.7.0

Em 30/12/2026, com a 0.7.0 instalada pelo catálogo no mesmo cluster:

- Os mesmos 26 de 27 ataques foram bloqueados.
- O uso normal deu 9 de 9, também depois de reiniciar as aplicações.
- Uma coleta nova de 1 hora, com as aplicações [reiniciadas no meio](descoberta.md#coletar), gerou certos os perfis dos quatro namespaces.

A hora de uso contínuo com as policies não foi repetida.

## O que o teste não cobre

- Um destino da internet que troca de IP: nenhum mudou durante o teste. O perfil gerado libera [o IP exato](descoberta.md#gerar-as-policies).
- Outras versões do OpenShift.

Para fazer o mesmo com a sua aplicação, siga a [descoberta de tráfego](descoberta.md#coletar).
