# Configuração

## Campos do perfil

`NetworkPolicyProfile` é um recurso de cluster, com o nome curto `npp`. O nome do perfil tem no máximo 63 caracteres.

| Campo | Padrão | Descrição |
|---|---|---|
| `spec.description` | vazio | Texto livre, mostrado na interface |
| `spec.mode` | `Enforce` | `Enforce` aplica; `DryRun` só relata no status. Ao voltar para `DryRun`, as policies já criadas ficam congeladas como estão. |
| `spec.namespaces` | nenhum | Namespaces em que o perfil vale, por nome exato ou padrão com `*` em qualquer posição |
| `spec.annotation` | ausente | Se presente, ativa o perfil também por anotação no namespace. `{}` usa os padrões abaixo. |
| `spec.annotation.key` | `netpol.luizfao.github.io/profile` | Chave da anotação |
| `spec.annotation.value` | nome do perfil | Valor esperado; sem espaços nem vírgulas |
| `spec.allowedSystemNamespaces` | nenhum | Namespaces de sistema liberados, por nome exato ou padrão com `*` em qualquer posição. Só libera; o namespace também precisa ser escolhido pelo perfil. |
| `spec.policies[].name` | obrigatório | Nome da policy. No namespace, o objeto se chama `<perfil>.<nome>`. |
| `spec.policies[].spec` | obrigatório | Especificação de NetworkPolicy do Kubernetes |
| `spec.policies[].clusterEgress` | nenhum | Regras de saída com os IPs deste cluster, somadas a `spec.egress`. Exige `Egress` em `policyTypes`. |

### clusterEgress

| Campo | Descrição |
|---|---|
| `type` | `ExternalNetworks`, `Routes` ou `APIServer`; cada tipo aparece no máximo uma vez por policy |
| `nodeMatch` | Só para `ExternalNetworks`. `MachineNetwork` (padrão) bloqueia a rede dos nós inteira; `Individual`, só o IP de cada nó. |
| `additionalCIDRs` | IPs ou redes que o operador não consegue descobrir. São bloqueados em `ExternalNetworks` e liberados nos outros dois. |

O que cada tipo gera:

- **`ExternalNetworks`**: `0.0.0.0/0`, exceto as redes de pods, de Services e dos nós, os IPs públicos dos nós, os VIPs, os endpoints da API, os IPs a que os nomes da API resolvem e `169.254.0.0/16`. A porta TCP da API, em geral 6443, fica fechada em **qualquer** IP. As demais portas TCP, UDP e SCTP ficam liberadas; ICMP (ping) para fora, não.
- **`Routes`**: o VIP das rotas, os IPs a que `*.apps` resolve e os pods do router, só em TCP 80 e 443.
- **`APIServer`**: os endpoints e os VIPs da API, na porta dela.

As regras são recalculadas quando um nó entra, sai ou muda de IP, e a cada 10 minutos para o restante. Elas cobrem só IPv4: em clusters dual-stack, a saída IPv6 fica bloqueada, a menos que você a libere em `spec.egress`.

### De onde vêm os IPs

| Valor | Origem |
|---|---|
| Redes de pods e de Services | `network.config.openshift.io/cluster` |
| Rede dos nós | `infrastructure.config.openshift.io/cluster`; se vazio, o `install-config` em `kube-system/cluster-config-v1` |
| VIPs da API e das rotas | `infrastructure.config.openshift.io/cluster` |
| Endpoints da API | EndpointSlice do Service `kubernetes` |
| Nomes da API e das rotas | DNS do cluster |

A tela **Endereços e Services** da interface mostra os valores encontrados e os avisos da descoberta. Se a leitura ou o DNS falharem, o operador mantém as policies como estão em vez de calcular com dados incompletos.

## Permissões

| Quem | Vê policies | Altera perfis | Altera NetworkPolicies |
|---|---|---|---|
| `cluster-admin` | Todas | Sim | Todas |
| ClusterRole `netpol-operator-admin` | Todas | Sim | Todas |
| ClusterRole `netpol-operator-namespace-editor` | As dos namespaces concedidos | Não | As dos namespaces concedidos |
| ClusterRole `netpol-operator-auditor` | As dos namespaces a que já tem acesso | Não | Não |
| `admin`, `edit` ou `view` em um namespace | As do namespace | Não | Não |

### Dar acesso a um grupo

Só um `cluster-admin` faz estas concessões, que ficam registradas na [auditoria](auditoria.md).

**Gestão de rede do cluster inteiro.** O grupo usa a interface e edita os perfis:

```sh
oc adm policy add-cluster-role-to-group netpol-operator-admin time-de-redes
```

**NetworkPolicies de um namespace.** O grupo cria e altera policies nele, por `oc` ou pelo console, e não edita perfis:

```sh
oc adm policy add-role-to-group netpol-operator-namespace-editor time-loja -n loja-web
```

Para um usuário, troque `group` por `user`. Para retirar, troque `add` por `remove`.

**Todos que já têm uma role.** Este exemplo libera, em cada namespace, quem tem `edit` ou `admin` nele:

```sh
oc label clusterrole netpol-operator-namespace-editor rbac.authorization.k8s.io/aggregate-to-edit=true
```

Para uma role própria, inclua nela as regras de [namespace_editor_role.yaml](../config/ui/namespace_editor_role.yaml).

> [!IMPORTANT]
> NetworkPolicies se somam. Quem recebe este acesso decide o que mais o namespace libera, além do perfil. As policies criadas pelo perfil continuam protegidas: só mudam por ele.

### Na interface

A interface usa o login do OpenShift e aplica as mesmas permissões. Quem não é administrador vê só a tela **Policies em uso**, com os namespaces a que tem acesso. Com a [descoberta de tráfego](descoberta.md) ligada, quem tem `netpol-operator-namespace-editor` também coleta o tráfego dos namespaces em que recebeu o papel.

### A trava de NetworkPolicies

O papel padrão `edit` permite criar e apagar NetworkPolicies no próprio namespace. Uma ValidatingAdmissionPolicy recusa essas operações para quem não recebeu um dos dois papéis do operador.

As contas da plataforma, como as do OpenShift GitOps, continuam funcionando sem os papéis. No GitOps, controle pelo `AppProject` quais aplicações podem criar `NetworkPolicy`. Um template com NetworkPolicies não funciona pelo console: use `oc process | oc apply`. Qualquer outra automação que crie NetworkPolicies, como um Argo CD próprio ou um operador de terceiros, precisa de um dos papéis. Para um namespace:

```sh
oc adm policy add-role-to-user netpol-operator-namespace-editor -z CONTA -n NAMESPACE
```

### Testes de policies

Só `cluster-admin` e `netpol-operator-admin` criam testes. O resultado mostra IPs dos nós e da API.

Para testar, o operador cria pods nos namespaces. Uma ValidatingAdmissionPolicy limita essa permissão a pods de teste, sem token, volumes ou privilégios. Para instalar sem os testes, retire `../tests` de [config/openshift/kustomization.yaml](../config/openshift/kustomization.yaml) e `--enable-policy-tests` de [args_patch.yaml](../config/openshift/args_patch.yaml).

Um teste pode ligar ou desligar o monitoramento do namespace enquanto roda. Outra trava, `netpol-operator-test-monitoring`, só aceita isso de quem pode alterar as NetworkPolicies dele. Depende do [painel de efetividade](#painel-de-efetividade).

Os pods usam a imagem do operador, e a trava só aceita ela. Se um webhook do cluster troca o endereço das imagens, os pods de teste são recusados: exclua dele o namespace do operador e os pods com o label `netpol.luizfao.github.io/test`. Se a imagem estiver no registry interno do OpenShift, os namespaces testados precisam poder baixá-la:

```sh
oc adm policy add-role-to-group system:image-puller system:serviceaccounts:NAMESPACE -n netpol-operator-system
```

### Painel de efetividade

O [painel](efetividade.md) lista os pods, lê os logs do OVN-Kubernetes e altera uma anotação dos namespaces, com uma trava que recusa qualquer outra mudança. Para instalar sem ele, ou em um cluster sem OVN-Kubernetes, retire `../effectiveness` de [config/openshift/kustomization.yaml](../config/openshift/kustomization.yaml) e `--enable-effectiveness` de [args_patch.yaml](../config/openshift/args_patch.yaml).

Se ele já estiver instalado, reinstale com essa mudança e apague o que sobrou:

```sh
oc delete clusterrolebinding,clusterrole netpol-operator-effectiveness
oc delete rolebinding,role netpol-operator-ovn-logs -n openshift-ovn-kubernetes
oc delete validatingadmissionpolicybinding,validatingadmissionpolicy netpol-operator-namespace-annotation
```

As anotações `k8s.ovn.org/acl-logging` continuam nos namespaces. Desligue o monitoramento antes.

### Instalar sem a trava

Retire `../admission` de [config/openshift/kustomization.yaml](../config/openshift/kustomization.yaml) antes de instalar. Para desligá-la em um cluster em que já está ativa:

```sh
oc delete validatingadmissionpolicybinding netpol-operator-networkpolicy-guard
```

Sem ela, valem as permissões padrão do OpenShift para NetworkPolicies, e o operador só cuida das policies dele. Mantenha-a ligada se o isolamento for obrigatório.

## Instalação

O que proteger antes de usar em produção está em [Segurança](seguranca.md).

Pelo console, as opções ficam em um formulário: veja [Instalar pelo catálogo](catalogo.md#opções). O resto desta seção trata da linha de comando.

`make deploy-openshift` aplica [config/openshift](../config/openshift), que reúne o operador, a interface, a trava, os testes, o [painel de efetividade](efetividade.md) e a [auditoria](auditoria.md). `make deploy-openshift-discovery` acrescenta a [descoberta de tráfego](descoberta.md). `make deploy` instala só o operador, sem interface nem trava.

### Perfil padrão

Na primeira vez que inicia, o operador cria o perfil [`isolamento-padrao`](uso.md#o-perfil-padrão), em simulação e sem namespaces. Ele guarda no ConfigMap `netpol-operator-default-profile`, do próprio namespace, que já fez isso, e não o cria outra vez.

### Armazenamento

A instalação cria um volume de 5 GiB na StorageClass padrão do cluster. Nele ficam a auditoria, as coletas de tráfego e a primeira medição do painel de efetividade. Antes de instalar, o `make` confere se há uma StorageClass padrão. Para usar outra, ou outro tamanho, edite [pvc.yaml](../config/storage/pvc.yaml).

Para instalar sem volume:

```sh
make deploy-openshift IMG=$IMG KUBECTL=oc STORAGE=false
```

Os dados passam a ficar em memória e se perdem quando o operador reinicia. O mesmo vale para `make deploy-openshift-discovery`. Use `STORAGE=false` também em cada atualização: sem ele, o volume volta a ser criado.

Em uma instalação que já tinha volume, `STORAGE=false` só deixa de usá-lo. O PVC `netpol-operator-data` continua lá, com os dados, até alguém apagá-lo.

### Opções

| Opção do operador | Padrão | Descrição |
|---|---|---|
| `--ui-bind-address` | `0` (desligada) | Endereço da interface. Só aceita loopback. Na instalação OpenShift, `127.0.0.1:8090`, acessível só pelo oauth-proxy do mesmo pod. |
| `--ui-insecure-no-auth` | `false` | Interface sem login, para desenvolvimento. Não use em um cluster. |
| `--data-dir` | vazio (`/data` na instalação OpenShift) | Diretório de um volume para o que deve sobreviver a reinícios. Sem ele, a [auditoria](auditoria.md), as coletas da [descoberta](descoberta.md) e a primeira medição do [painel de efetividade](efetividade.md) ficam em memória. |
| `--audit-retention-days` | `365` | Dias que a auditoria fica no volume; `0` guarda para sempre |
| `--webhook-cert-path` | vazio | Certificado do webhook da auditoria. Sem ele, o que vem de `oc` é registrado sem o usuário. |
| `--discovery-bind-address` | `0` (desligada) | Endereço que recebe os fluxos do Network Observability, por HTTPS. Liga a [descoberta de tráfego](descoberta.md). |
| `--discovery-cert-dir` | vazio | Diretório com `tls.crt` e `tls.key` desse endereço |
| `--discovery-token-file` | vazio | Arquivo com o token exigido de quem envia fluxos, com ao menos 32 caracteres |
| `--zap-devel` | `false` | Log em texto e mais detalhado, no lugar de JSON |
| `--enable-policy-tests` | `false` | Executa os `NetworkPolicyTest`. Exige [config/tests](../config/tests), com a imagem do operador no lugar de `controller:latest` em `pod_guard.yaml`; ligado na instalação OpenShift. |
| `--enable-effectiveness` | `false` | Liga o [painel de efetividade](efetividade.md). Exige [config/effectiveness](../config/effectiveness); ligado na instalação OpenShift. |
| `--leader-elect` | `false` | Eleição de líder; ligada na instalação |

A imagem do oauth-proxy vem de `registry.redhat.io`. Em clusters desconectados, troque-a pelo seu mirror em [deployment_patch.yaml](../config/openshift/deployment_patch.yaml).

### Rede do operador

O namespace do operador já nasce com NetworkPolicies:

| Pod | Recebe conexões de | Conecta-se a |
|---|---|---|
| Operador | Router, monitoramento, API do cluster e, com a descoberta, Network Observability | DNS, porta 6443 (API) e porta 443 (login), fora da rede dos pods |
| Instalador do catálogo | Ninguém | DNS e porta 6443 (API) |
| Pods de teste | Todos | Todos: eles são a comparação do `NetworkPolicyTest` |
| Qualquer outro | Ninguém | Ninguém |

Na instalação pela linha de comando, a rede dos pods não é excluída sozinha. Para excluí-la, acrescente em `to`, nas regras das portas 6443 e 443 de `config/openshift/networkpolicy.yaml`, um `ipBlock` com `cidr: 0.0.0.0/0` e, em `except`, as redes de `oc get network cluster -o jsonpath='{.status.clusterNetwork[*].cidr}'`. Na 443, some um `namespaceSelector` com o label `policy-group.network.openshift.io/ingress: ""`, onde fica o router.

Se a API ou o login do seu cluster usam outras portas, libere-as. Para ver a porta da API:

```sh
oc -n default get endpointslices kubernetes -o jsonpath='{.ports[*].port}{"\n"}'
```

NetworkPolicies se somam, então basta criar outra. Este exemplo libera a porta 7443 para o operador e o instalador:

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: api-do-cluster
  namespace: netpol-operator-system
spec:
  podSelector:
    matchExpressions:
    - {key: app.kubernetes.io/name, operator: In, values: [netpol-operator, netpol-operator-installer]}
  policyTypes: [Egress]
  egress:
  - ports:
    - {protocol: TCP, port: 7443}
```

Na instalação pelo catálogo, também dá para liberar toda a saída do operador, sem mudar o resto: desligue **Restringir a saída do operador**.

### Desinstalar

Para uma instalação pelo catálogo, siga [Remover](catalogo.md#remover).

> [!CAUTION]
> Remover o CRD apaga os perfis e, com eles, todas as policies que o operador criou. Os namespaces ficam sem essas restrições. O volume da auditoria também é apagado com o namespace do operador; exporte os registros antes.

```sh
oc delete npt --all -A   # antes de parar o operador, que apaga os pods de teste
oc delete validatingadmissionpolicybinding,validatingadmissionpolicy netpol-operator-networkpolicy-guard netpol-operator-test-pods netpol-operator-test-monitoring
oc delete clusterrolebinding,clusterrole netpol-operator-tests netpol-operator-effectiveness
oc delete rolebinding,role netpol-operator-ovn-logs -n openshift-ovn-kubernetes
oc delete validatingadmissionpolicybinding,validatingadmissionpolicy netpol-operator-namespace-annotation
oc delete validatingwebhookconfiguration netpol-operator-audit
oc delete route,service netpol-operator-ui -n netpol-operator-system
oc delete clusterrole netpol-operator-admin netpol-operator-namespace-editor netpol-operator-auditor
make undeploy KUBECTL=oc
```
