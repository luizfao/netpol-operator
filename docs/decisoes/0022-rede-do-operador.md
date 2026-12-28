# 0022: O namespace do operador começa isolado

2026-12-28. Aceita.

## Contexto

O operador só restringia as conexões que o pod dele recebe. A saída era livre, e o instalador e qualquer outro pod do namespace não tinham NetworkPolicy. Luiz pediu proteção contra ataques e movimentação lateral desde a instalação.

## Decisão

- **Bloqueio padrão no namespace**, de entrada e saída. Cada pod recebe só o que usa.
- **A policy do instalador vem no pacote.** O OLM aceita NetworkPolicy desde o OpenShift 4.17, o mínimo do operador, e a cria na instalação.
- **A saída é liberada por porta, não por IP.** Os IPs da API e do login mudam, e uma regra desatualizada deixaria o operador parado. O instalador do catálogo exclui a rede dos pods, que quase nunca muda: essas portas não alcançam outros namespaces, menos o router. O preço é que elas ficam abertas para fora do cluster. Sem a interface, a 443 fecha.
- **As portas são fixas.** Descobrir a da API daria mais uma permissão ao instalador e não o ajudaria: ele mesmo já precisa dela para começar. Quem usa outra porta soma uma NetworkPolicy.
- **Os pods de teste ficam de fora.** Eles são o controle dos testes ([0011](0011-testes-com-trafego-real.md)) e precisam alcançar qualquer destino.
- **Desligar a restrição libera só a saída do operador.** O bloqueio dos outros pods continua.

## Consequências

- Outra aplicação instalada nesse namespace para de se comunicar. Ele é só do operador.
- Uma função nova que se conecte a outro destino precisa mudar `config/openshift/networkpolicy.yaml`.
