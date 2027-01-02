# Guia de uso

- [O perfil padrão](#o-perfil-padrão)
- [Criar um perfil](#criar-um-perfil)
- [Aplicar a um grupo de namespaces](#aplicar-a-um-grupo-de-namespaces)
- [Liberar destinos de saída](#liberar-destinos-de-saída)
- [Namespaces de sistema](#namespaces-de-sistema)
- [Adotar namespaces que já têm policies](#adotar-namespaces-que-já-têm-policies)
- [Testar as policies](#testar-as-policies)
- [Resolver problemas](#resolver-problemas)

## O perfil padrão

A instalação cria o perfil `isolamento-padrao`, em simulação e sem namespaces. Ele não muda nada até você incluir namespaces nele e mudar o modo para `Enforce`.

| Sentido | O que ele libera |
|---|---|
| Entrada | Pods do mesmo namespace, router do OpenShift, monitoramento da plataforma e das aplicações |
| Saída | DNS, pods do mesmo namespace, rotas do cluster (80 e 443) e redes externas. Outros namespaces, nós e API ficam bloqueados. |

Uma aplicação que acessa um banco ou outra aplicação do cluster em outro namespace precisa de mais regras: edite o perfil ou crie outro.

O perfil é seu depois de criado. Você pode editá-lo ou apagá-lo, e as atualizações do operador não o alteram nem o recriam. Para recebê-lo de novo depois de apagar, apague também a marca e reinicie o operador:

```sh
oc -n netpol-operator-system delete configmap netpol-operator-default-profile
oc -n netpol-operator-system rollout restart deployment/netpol-operator-controller-manager
```

## Criar um perfil

Pela interface, use **Perfis > Criar perfil**. Ela abre com um isolamento de entrada e saída pronto para ajustar. **Validar** submete tudo à API do cluster sem gravar nada, e **Criar** grava o perfil, que começa em simulação.

Por YAML, parta de [isolamento-padrao.yaml](../config/samples/isolamento-padrao.yaml). O campo `spec` de cada policy é o mesmo de uma NetworkPolicy do Kubernetes.

Quando o perfil está em `Enforce`, a interface mostra antes de gravar quais namespaces passam a ter as policies, quais as têm atualizadas e quais deixam de tê-las. Nada muda até você confirmar. Se você sair do editor com alterações não salvas, ela avisa.

Mude o modo para `Enforce` depois de conferir o status e a aba **Policies neste cluster**.

## Aplicar a um grupo de namespaces

Liste no perfil os namespaces em que ele vale. Nada muda nos namespaces:

```yaml
spec:
  namespaces:
  - loja-web
  - financeiro-*   # todos que começam com "financeiro-", inclusive os futuros
  - app-*-xyz      # app-homol1-xyz, app-homol2-xyz
```

O `*` vale em qualquer posição e substitui qualquer trecho do nome. Se vier no início, use aspas no YAML: `"*-homol"`.

`"*"` sozinho vale para todos os namespaces que não são de sistema. Um nome que ainda não existe aparece como `NotFound` e recebe as policies assim que for criado.

Na interface, a tela **Namespaces** inclui ou retira vários de uma vez da lista do perfil, e mostra o que muda antes de gravar:

- Ela começa pelas aplicações. Mude o tipo para **Plataforma** ou **Todos** para ver os namespaces de sistema.
- **Selecionar os … da lista** marca só os que o filtro mostra.
- Os selecionados aparecem acima da lista. **A ação vale para todos eles**, inclusive os que o filtro atual esconde.

Um namespace pode estar em vários perfis. NetworkPolicies se somam: o que um perfil libera, outro não consegue fechar.

### Ativar também por anotação

Opcional, para quem prefere escolher o perfil no manifesto do namespace. Ligue no perfil:

```yaml
spec:
  annotation: {}
```

Quem pode alterar o namespace pode retirar a anotação e, com ela, as policies. Para um isolamento obrigatório, use `spec.namespaces`.

E anote o namespace, com um ou mais perfis separados por vírgula:

```sh
oc annotate namespace loja-api netpol.luizfao.github.io/profile=isolamento-padrao
```

### Retirar

Voltar o perfil para `DryRun` não remove nada: as policies que ele já aplicou continuam valendo, sem atualização.

Tirar o namespace da lista remove as policies que o perfil criou nele. Excluir um perfil remove as policies dele de todos os namespaces, que ficam sem essas restrições.

## Liberar destinos de saída

| Destino | Como liberar |
|---|---|
| Aplicação ou banco dentro do cluster | Na interface, **Service do cluster**. Em YAML, `namespaceSelector` e `podSelector` com a porta do pod. |
| Tudo que está fora do cluster | `clusterEgress` do tipo `ExternalNetworks` |
| Rotas `*.apps` do próprio cluster | `clusterEgress` do tipo `Routes` |
| API do cluster | `clusterEgress` do tipo `APIServer` |
| Um servidor específico fora do cluster | `ipBlock` com o IP e a porta |
| A API de outro cluster | `ipBlock` com o IP dela e a porta 6443, que `ExternalNetworks` não libera |

> [!IMPORTANT]
> Não libere o ClusterIP de um Service. O OVN-Kubernetes avalia a policy depois de traduzir o ClusterIP para o pod de destino, e a regra não teria efeito. Pelo mesmo motivo, a porta é a do pod: o DNS do OpenShift é 5353, não 53.

Se a rede dos nós também tiver bancos ou outros servidores que as aplicações acessam, use `nodeMatch: Individual` em `ExternalNetworks`. O padrão bloqueia essa rede inteira.

## Namespaces de sistema

`default`, `openshift`, `openshift-*`, `kube-*` e o namespace do operador só recebem policies se estiverem em duas listas do perfil:

```yaml
spec:
  namespaces: [openshift-gitops]
  allowedSystemNamespaces: [openshift-gitops]
```

Se faltar a segunda lista, o namespace aparece como `Blocked` e nada é criado nele. Padrões com `*` nunca alcançam namespaces de sistema não liberados. Antes de liberar um deles:

- Mantenha o perfil em `DryRun` até conferir as policies geradas.
- Pods em host network, como os do etcd e do kube-apiserver, não são afetados por NetworkPolicy.
- Não encontramos confirmação de que a Red Hat dá suporte a NetworkPolicies próprias em `openshift-*`. Consulte o suporte antes de usar em produção.

## Adotar namespaces que já têm policies

O operador nunca altera nem apaga uma policy que não criou. Como as policies se somam, uma antiga mais aberta continua valendo ao lado das novas. A migração segura é:

1. Aplique o perfil em `Enforce`.
2. Confira em **Policies em uso** as marcadas como **criada fora do operador**.
3. Teste a aplicação e então remova as antigas.

## Testar as policies

O teste abre conexões reais a partir de pods temporários e confere se o tráfego segue as NetworkPolicies em vigor no namespace, tenham elas vindo de um perfil ou não. Na interface, abra **Testes** e escolha o namespace. Por YAML:

```yaml
apiVersion: netpol.luizfao.github.io/v1alpha1
kind: NetworkPolicyTest
metadata:
  name: antes-da-producao
  namespace: loja-web
spec:
  destinations:            # opcional, além dos destinos padrão
  - {host: registry.redhat.io, port: 443}
  podLabels: {app: loja}   # opcional, para policies que escolhem pods por label
  monitoring: true         # opcional: monitora os bloqueios só durante o teste; false pausa o monitoramento
```

```sh
oc get npt -n loja-web
oc get npt antes-da-producao -n loja-web -o jsonpath='{range .status.checks[*]}{.result}{"\t"}{.expected}{"\t"}{.actual}{"\t"}{.description}{"\t"}{.address}{"\n"}{end}'
```

Ele testa a saída para o DNS, a API, as rotas, os nós, outro namespace e os destinos que você incluir. Na entrada, testa os pods da aplicação a partir do mesmo namespace e de outro. Leva cerca de um minuto, e os pods são apagados no fim.

| Resultado | Significado |
|---|---|
| `Pass` (Conforme) | A conexão passou ou parou, como as policies definem |
| `Fail` (Divergente) | O tráfego contrariou as policies. Pode ser outra camada, como AdminNetworkPolicy ou EgressFirewall. |
| `Inconclusive` (Inconclusivo) | O destino também não responde fora do namespace, ou as policies liberam só parte dos endpoints dele |

`Pass` significa que o tráfego segue as policies, não que elas sejam suficientes. Confira também a coluna do esperado: um `Allowed` para a API pode ser exatamente o que você quer fechar.

Com `podLabels`, os pods de teste não recebem tráfego da aplicação: eles nunca ficam prontos. O teste é recusado se um Service com `publishNotReadyAddresses: true` selecionar esses labels, como os que formam o cluster do JBoss EAP. Nesse caso, deixe `podLabels` de fora: as policies que valem para todos os pods e a entrada nos pods da aplicação são testadas mesmo assim.

O seletor **Monitorar os bloqueios durante o teste** liga ou desliga o [monitoramento](efetividade.md) do namespace. No fim, ele volta a como estava, e os bloqueios registrados ficam em **Efetividade** por 24 horas. Ligado, mostra o que cada conexão do teste gerou no log do OVN. Desligado, evita que as conexões do teste entrem na contagem de um namespace já monitorado, mas os outros bloqueios desse período também ficam sem registro. Por YAML, sem o campo `monitoring`, o teste não mexe no monitoramento.

A entrada vinda do router e do monitoramento não é testada. Confira a Route da aplicação à parte.

## Acompanhar os bloqueios

Em **Namespaces**, selecione os namespaces e clique em **Ativar monitoramento**, ou ligue a chave em **Efetividade**, para ver o que as policies bloqueiam, com origem, destino e porta. A tela também mostra quanto do cluster está protegido e o que mudou desde a instalação. Veja [Efetividade das policies](efetividade.md).

## Visão geral

É a primeira tela para quem administra os perfis. Ela mostra quantas aplicações têm as policies de um perfil, os perfis, os pods protegidos e os bloqueios do dia, e duas listas:

- **Próximos passos**: o caminho da descoberta do tráfego ao acompanhamento dos bloqueios, com o que já foi feito.
- **Precisa de atenção**: perfis com namespaces sem as policies, o último teste de um namespace com divergência e avisos sobre os endereços do cluster.

Quem não administra os perfis começa por **Policies em uso**, com as dos namespaces a que tem acesso. A lista mostra as das aplicações; mude o tipo para ver também as da plataforma.

## Ajuda e versão instalada

O botão **?**, no alto da interface, abre a ajuda. Ela mostra a versão instalada, os recursos opcionais ligados e os endereços da documentação dessa versão. O operador não consulta a internet para isso: os links abrem no seu navegador.

## Resolver problemas

Na interface, abra o perfil: a página dele mostra a situação, o motivo e o que fazer em cada namespace. Pela linha de comando, veja o status:

```sh
oc get npp
oc get npp NOME -o jsonpath='{range .status.namespaces[*]}{.name}{"\t"}{.state}{"\t"}{.message}{"\n"}{end}'
```

| Estado | Significado | O que fazer |
|---|---|---|
| `Applied` | As policies estão em dia | Nada |
| `DryRun` | O perfil está em simulação | Mude `mode` para `Enforce` quando quiser aplicar |
| `Blocked` | Namespace de sistema não liberado | Veja [Namespaces de sistema](#namespaces-de-sistema) |
| `NotFound` | O perfil cita um namespace que não existe | Corrija o nome, ou crie o namespace |
| `Conflict` | Já existe uma policy com o mesmo nome, criada por outra pessoa | Renomeie uma das duas. O operador tenta de novo a cada 5 minutos. |
| `Error` | Uma policy é inválida, a descoberta de IPs falhou ou a cota de NetworkPolicies do namespace não comporta o perfil | Leia a mensagem. As policies que já existiam continuam como estavam. O operador tenta de novo a cada 5 minutos. |

**O namespace está anotado e não aparece no status.** O perfil não tem `spec.annotation`, ou o valor da anotação é diferente do nome dele.

**A aplicação parou de resolver nomes.** Falta liberar o DNS na saída. A interface avisa quando isso acontece.

**A Route responde 503.** A entrada precisa liberar o router. Se ele for publicado por `HostNetwork`, libere também o grupo `host-network`, como no exemplo.

**A API pública continua acessível a partir dos pods.** `ExternalNetworks` fecha a porta dela em qualquer IP. Confira se outra regra ou policy não a libera. Se a API for publicada na porta 443, a tela **Endereços e Services** avisa: informe o IP público em `additionalCIDRs`.

**`oc` recusa a alteração de uma NetworkPolicy.** É a trava. Veja [quem pode alterar](configuracao.md#permissões).

Os logs do operador ficam em:

```sh
oc -n netpol-operator-system logs deployment/netpol-operator-controller-manager -c manager
```
