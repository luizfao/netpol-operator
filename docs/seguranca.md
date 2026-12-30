# Segurança

O operador altera NetworkPolicies no cluster inteiro. Quem o controla controla o isolamento de rede. Esta página diz o que ele protege, o que configurar e o que uma mudança no código precisa respeitar.

## O que protege o quê

| Risco | Proteção |
|---|---|
| Alguém abre a rede com uma policy própria | A [trava](configuracao.md#a-trava-de-networkpolicies) só aceita quem recebeu um papel do operador |
| Alguém altera uma policy do perfil | A trava recusa; sem ela, o operador restaura ([0014](decisoes/0014-policies-do-operador.md)) |
| A interface dá mais poder do que o usuário tem | O servidor valida o token e consulta o RBAC do usuário em cada rota |
| Outro site age com a sessão do usuário | Gravações exigem um cabeçalho próprio, e a página só carrega arquivos do servidor |
| Alguém chega à interface sem passar pelo login | Ela só escuta em loopback, e a NetworkPolicy do namespace só aceita o router e o monitoramento |
| O container é invadido | Sem root, sem capabilities, com disco somente leitura. A conta do operador só tem os verbos que o código usa. |
| Um pod isolado usa a API do cluster | `ExternalNetworks` fecha a porta dela em qualquer IP ([0021](decisoes/0021-porta-da-api.md)) |
| Um pod obtém as credenciais do nó pela nuvem | `ExternalNetworks` exclui `169.254.0.0/16` |
| O pod do operador é usado para alcançar o resto da rede | O namespace começa isolado, e o operador só alcança o DNS, a API e o login ([0022](decisoes/0022-rede-do-operador.md)) |
| A instalação bloqueia ou libera tráfego sem ninguém pedir | O perfil padrão nasce em simulação, sem namespaces e sem anotação ([0024](decisoes/0024-perfil-padrao.md)) |
| O operador cria pods para testar policies | A permissão é separada, em `config/tests`, e outra trava só aceita pods de teste: com a imagem do operador, sem conta, token, volume, variável ou privilégio ([0011](decisoes/0011-testes-com-trafego-real.md)) |
| Alguém vê com quem uma aplicação fala | Ver uma coleta de tráfego exige a mesma permissão que alterar as NetworkPolicies do namespace |
| O operador altera um namespace além do necessário | Outra trava só aceita que ele mude a anotação do log do OVN: nunca labels, outras anotações ou a existência do namespace ([0016](decisoes/0016-efetividade.md)) |
| Alguém usa um teste para desligar o monitoramento | A interface e uma trava só aceitam a troca de quem pode alterar as NetworkPolicies do namespace ([0018](decisoes/0018-monitoramento-nos-testes.md)) |
| Alguém vê onde a rede está aberta ou quem foi bloqueado | O [painel de efetividade](efetividade.md) só mostra os namespaces cujas NetworkPolicies o usuário pode alterar |
| Alguém envia tráfego falso para a descoberta | O receptor exige TLS e token, e a NetworkPolicy só aceita o namespace `netobserv` |
| O instalador do catálogo dá permissões a quem não devia | Ele só associa papéis fixos do pacote, não os altera, e não lê segredos ([0020](decisoes/0020-catalogo-olm.md)) |
| Alguém sem acesso cria testes de policies | Só quem edita perfis pode criá-los; na instalação pelo catálogo, outra trava garante isso |
| Uma mudança fica sem registro | A interface, o operador e um webhook registram quem fez; uma comparação periódica confere o cluster ([0012](decisoes/0012-auditoria.md)) |
| Um usuário sobrecarrega o operador | Pedidos e perfis têm limite de tamanho e de quantidade, e cada usuário tem um limite de pedidos ao mesmo tempo |
| Uma dependência tem falha conhecida | O CI consulta a base de vulnerabilidades do Go a cada mudança e toda semana |

## Antes de usar em produção

**Acesso**

- Não dê `edit` nem `admin` em `netpol-operator-system` a quem não administra o cluster, e não rode outras aplicações nele.
- Trate `netpol-operator-admin` como acesso de administrador de rede: um perfil alcança qualquer namespace.
- Dê `netpol-operator-namespace-editor` só a quem pode decidir a rede do namespace. NetworkPolicies se somam, então quem recebe o papel pode liberar mais do que o perfil.
- Só dê a permissão de criar `networkpolicytests` a administradores de rede.
- Reveja quem tem `edit` ou `view` no cluster inteiro. Na instalação pelo catálogo, esses papéis também valem para os recursos do operador.

**Cobertura das policies**

- Mantenha a trava instalada.
- Crie um perfil de base para `"*"`, com `podSelector: {}`, para que nenhum namespace ou pod dependa só de um perfil específico. Comece em `DryRun`.
- Confira a lista de namespaces antes de excluir um perfil: as policies dele são removidas.
- Prefira `spec.namespaces` à anotação, que quem altera o namespace pode retirar.
- NetworkPolicy não vale para pods em host network nem para redes secundárias. Controle quem os cria, com as SCCs e com o RBAC de `UserDefinedNetwork`.
- Se usa GitOps, permita `NetworkPolicy` no `AppProject` só às aplicações que precisam dela.
- Veja os avisos em **Endereços e Services** e informe em `additionalCIDRs` os IPs públicos da API e das rotas que o operador não encontrar.
- Revise as conexões antes de aplicar um perfil gerado pela [descoberta](descoberta.md).

**Instalação**

- Retire o que não for usar: os testes (`../tests` e `--enable-policy-tests`), o [painel de efetividade](configuracao.md#painel-de-efetividade) e a descoberta. Cada um acrescenta permissões ao operador.
- Com a descoberta ligada, restrinja a leitura do `FlowCollector` e do namespace `netobserv`, e [troque o token](descoberta.md#trocar-o-token) depois das coletas.
- No catálogo, use a [aprovação manual das atualizações](catalogo.md#atualizar).
- Fixe a imagem do operador e a do oauth-proxy por digest (`imagem@sha256:…`).
- Use `ResourceQuota` nos namespaces das aplicações, com limite também para `services` e `count/networkpolicies.networking.k8s.io`.

**Registro**

- Mantenha o volume da [auditoria](auditoria.md), que a instalação padrão cria.
- Envie para fora do cluster os logs do pod do operador, a auditoria da API e o log do OVN. Em uma investigação, use as três fontes.
- Apague as [coletas de tráfego](descoberta.md) de um namespace antes de excluí-lo.

## Regras para mudanças

1. Toda rota nova consulta o RBAC do usuário antes de ler ou gravar e tem um teste com um usuário sem permissão.
2. Dados de um namespace só vão para quem pode ver aquele tipo de dado naquele namespace.
3. Permissão nova da conta do operador: só os verbos usados, com `resourceNames` quando o nome é fixo. Os testes do controlador rodam com `config/rbac/role.yaml`, então uma permissão que falte aparece neles.
4. Fora o instalador do catálogo, que cria dois Secrets e associa papéis fixos ([0020](decisoes/0020-catalogo-olm.md)), o operador não recebe `secrets`, `pods/exec`, `impersonate`, `bind`, `escalate` nem verbos com `*`. Se uma função parecer precisar disso, registre uma decisão antes.
5. Porta nova: autenticação própria e uma regra em [networkpolicy.yaml](../config/openshift/networkpolicy.yaml).
6. Tokens, cookies e cabeçalhos de autenticação nunca vão para logs, auditoria ou status.
7. O que vem do cluster ou da rede (nomes, labels, DNS, URIs) entra na página como texto e tem limite de tamanho e de quantidade.
8. Uma falha fecha: sem dados completos, o operador não gera regra nem amplia acesso.
9. Imagens por digest, actions por commit, e `make lint` e `make vuln` sem avisos.
10. O acesso é conferido antes de ler o corpo do pedido, e o tamanho do que ele pede tem limite: o operador roda com pouca memória e atende o cluster inteiro.
11. O que o código guarda de objetos do cluster passa por `cluster.CacheOptions`, que descarta o que não é usado.
12. Uma falha encontrada, mesmo já corrigida, não é descrita em issue, pull request, commit, CHANGELOG ou neste diretório. O texto público diz o que mudou e o que o administrador precisa fazer. O resto segue o [SECURITY.md](../SECURITY.md).
