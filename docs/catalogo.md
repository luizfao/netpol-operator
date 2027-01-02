# Instalar pelo catálogo

Instala o operador pelo console do OpenShift, com as opções em um formulário. Para fazer tudo por `oc`, siga [o README](../README.md#instalar).

> [!NOTE]
> Testado no OpenShift 4.20.49 com a versão 0.5.2: instalar, atualizar, remover e instalar de novo, por `oc`. No 4.22.20, com versões de teste da 0.8.0: instalar pelo formulário do console e atualizar. Use primeiro em um cluster de teste.

## Antes de começar

- OpenShift 4.17 ou mais novo, com OVN-Kubernetes.
- Um usuário `cluster-admin`.
- Uma StorageClass padrão, ou o volume desligado no formulário.
- Acesso do cluster a `ghcr.io` e `registry.redhat.io`.
- Só para a descoberta de tráfego: o operador [Network Observability](https://docs.redhat.com/pt-br/documentation/openshift_container_platform/4.22/html/network_observability/installing-network-observability-operators). Ele não é instalado junto.

## 1. Adicione o catálogo

Uma vez por cluster. No console, use o botão **+** (Import YAML); na linha de comando, `oc apply -f`:

```yaml
apiVersion: operators.coreos.com/v1alpha1
kind: CatalogSource
metadata:
  name: netpol-operator
  namespace: openshift-marketplace
spec:
  sourceType: grpc
  image: ghcr.io/luizfao/netpol-operator-catalog:latest
  displayName: NetPol Operator
  publisher: luizfao
  grpcPodConfig:
    securityContextConfig: restricted
  updateStrategy:
    registryPoll:
      interval: 60m
```

O mesmo arquivo está em [catalogsource.yaml](../catalog/catalogsource.yaml).

## 2. Instale

1. Abra a tela de operadores: **Ecosystem > Software Catalog** ou, em versões anteriores, **Operators > OperatorHub**.
2. Procure **NetPol Operator** e clique em **Install**.
3. Mantenha o namespace sugerido, `netpol-operator-system`. Em **Update approval**, escolha **Manual** para decidir quando atualizar.

Esta tela é do OpenShift e não aceita opções nossas. Ela só coloca o instalador no cluster.

## 3. Escolha as opções

Terminada a instalação, o console oferece o botão para criar a **Instalação do NetPol Operator**. Preencha o formulário e clique em **Create**.

> [!WARNING]
> Com a trava ligada, só administradores criam, alteram ou apagam NetworkPolicies no cluster inteiro. Se times ou pipelines gerenciam as próprias policies, desligue-a ou [dê o acesso a eles](configuracao.md#dar-acesso-a-um-grupo) antes.

Acompanhe em **Situação**. Quando `Available` for `True`, o endereço da interface aparece no mesmo lugar. Continue no [passo 2 do quickstart](quickstart.md#2-escolha-onde-aplicar-o-perfil-padrão), que usa o [perfil padrão](uso.md#o-perfil-padrão) já criado.

## Opções

| No formulário | Campo | Padrão |
|---|---|---|
| Trava de NetworkPolicies | `networkPolicyGuard` | ligada |
| Restringir a saída do operador | `restrictEgress` | ligada; veja [Rede do operador](configuracao.md#rede-do-operador) |
| Interface web | `webInterface` | ligada |
| Guardar os dados em um volume | `storage` | ligado |
| Tamanho do volume | `storageSize` | `5Gi`; só aumenta |
| StorageClass | `storageClassName` | a padrão do cluster; só vale ao criar o volume |
| Identificar o autor das alterações | `auditWebhook` | ligado |
| Dias de auditoria | `auditRetentionDays` | `365`; `0` guarda para sempre |
| Testes das policies | `policyTests` | ligados |
| Painel de efetividade | `effectivenessPanel` | ligado |
| [Descoberta de tráfego](descoberta.md) | `trafficDiscovery` | desligada; precisa do [Network Observability](https://docs.redhat.com/pt-br/documentation/openshift_container_platform/4.22/html/network_observability/installing-network-observability-operators) |
| Namespace do Network Observability | `flowCollectorNamespace` | `netobserv` |
| CPU e memória do operador | `resources` | `10m` e `64Mi`, com limite de `500m` e `512Mi` |
| Imagem do oauth-proxy | `oauthProxyImage` | a do pacote |
| Logs detalhados | `debugLogs` | desligados |

Para mudar depois, edite o `NetPolOperator` chamado `cluster`, no console ou com `oc edit netpoloperator cluster`. Desligar uma opção retira os objetos e as permissões dela; o volume fica. Mude as opções só por aqui: o que for alterado direto no Deployment e nos outros objetos volta em até um minuto.

Testes criados antes de a opção **Testes das policies** ser ligada não rodam: crie outros.

## Já instalei pela linha de comando

Instale pelo catálogo no mesmo namespace. O instalador substitui o Deployment, aproveita o volume e mantém os perfis. As opções passam a ser as do formulário. Exporte a [auditoria](auditoria.md) antes.

## Atualizar

O cluster procura versões novas a cada hora. Com aprovação manual, a atualização espera por você em **Installed Operators**. Em produção, prefira a manual e leia o [CHANGELOG](../CHANGELOG.md) antes de aprovar.

A instalação por `oc` do README usa a aprovação automática. Para trocar:

```sh
oc -n netpol-operator-system patch subscription.operators.coreos.com netpol-operator \
  --type=merge -p '{"spec":{"installPlanApproval":"Manual"}}'
```

## Remover

> [!CAUTION]
> Apagar os perfis apaga as policies que eles criaram. A opção de apagar os recursos na tela de desinstalação do console inclui os perfis.

1. Apague a instalação. O operador, a interface e as travas saem junto. As policies já aplicadas continuam.

   ```sh
   oc delete npt --all -A
   oc delete netpoloperator cluster
   ```

2. Em **Installed Operators**, desinstale o **NetPol Operator**. Se você pular o passo 1, o operador e as travas continuam no cluster.
3. Para apagar também a auditoria, apague o namespace `netpol-operator-system`. Para apagar os perfis e as policies deles, apague os CRDs `*.netpol.luizfao.github.io`.

Se for instalar de novo, considere que:

- As travas não valem enquanto o operador estiver removido.
- O [perfil padrão](uso.md#o-perfil-padrão) só é criado de novo se o namespace do operador tiver sido apagado.
- A instalação nova gera outro token para a descoberta de tráfego. Copie-o para o `FlowCollector`, como em [Trocar o token](descoberta.md#trocar-o-token), ou o operador recusa os envios.

## Resolver problemas

| Sintoma | Verifique |
|---|---|
| O operador não aparece na tela | `oc -n openshift-marketplace get pods`. Com `ImagePullBackOff`, a imagem do catálogo está privada ou o cluster não alcança o `ghcr.io`. |
| A instalação para em `ImagePullBackOff` ou falha ao abrir o pacote | O pacote `netpol-operator-bundle` ou a imagem `netpol-operator` está privada |
| `NoDefaultStorageClass` | Preencha a StorageClass ou desligue o volume |
| `SharedNamespace` | O namespace tem outra aplicação, que ficaria sem rede: o operador isola todos os pods do namespace dele. Reinstale-o em um namespace próprio, como `netpol-operator-system`. |
| `OVNKubernetesMissing` | O cluster não usa OVN-Kubernetes. Desligue o painel de efetividade. |
| `TrafficSource` em `False` | Falta instalar o [Network Observability](https://docs.redhat.com/pt-br/documentation/openshift_container_platform/4.22/html/network_observability/installing-network-observability-operators) |
| A descoberta não mostra dados, ou mostra menos do que deveria | Os [passos do `FlowCollector`](descoberta.md#instalar): envio, `additionalNamespaces` e filtro |
| O instalador reinicia sem parar, com `i/o timeout` no log | A API do cluster não usa a porta 6443. [Libere a porta](configuracao.md#rede-do-operador). |
| `Starting` por muito tempo | `oc -n netpol-operator-system get pods` e os eventos do pod |
