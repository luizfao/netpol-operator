# Quickstart

Ao final, um namespace de teste terá entrada e saída isoladas por um perfil.

Este guia instala por manifestos, a partir de uma cópia do repositório. Serve para quem não usa o OLM ou gera a própria imagem. O caminho mais simples, sem baixar nada, é [o do README](../README.md#instalar). Se você instalou [pelo catálogo](catalogo.md), comece no passo 2.

## Antes de começar

- OpenShift 4.17 ou mais novo, com OVN-Kubernetes. A trava de NetworkPolicies usa ValidatingAdmissionPolicy, disponível a partir dessa versão.
- `oc` com um usuário `cluster-admin`.
- `make` e `openssl`.
- Uma StorageClass padrão no cluster, para o volume de 5 GiB da auditoria. Sem ela, [instale sem volume](configuracao.md#armazenamento).
- Acesso do cluster a `ghcr.io`, de onde vem a imagem. Se ele não tiver, [gere a sua](#gerar-a-própria-imagem).

> [!NOTE]
> A descoberta de tráfego não faz parte deste guia. Ela precisa de outro operador, o [Network Observability](https://docs.redhat.com/pt-br/documentation/openshift_container_platform/4.22/html/network_observability/installing-network-observability-operators), e tem [instalação própria](descoberta.md#instalar).

## 1. Instale

```sh
export IMG=ghcr.io/luizfao/netpol-operator:v0.7.0
make deploy-openshift IMG=$IMG KUBECTL=oc
oc -n netpol-operator-system rollout status deployment/netpol-operator-controller-manager
```

> [!WARNING]
> A instalação ativa uma trava no cluster inteiro: a partir daí, só administradores criam, alteram ou apagam NetworkPolicies. Se times ou pipelines gerenciam as próprias policies, leia [Instalar sem a trava](configuracao.md#instalar-sem-a-trava) antes.

Se você está atualizando uma instalação sem volume, este passo cria um. Os registros que estavam em memória se perdem no reinício; exporte a auditoria antes. Para continuar sem volume, acrescente `STORAGE=false`.

### Gerar a própria imagem

Só é necessário se o cluster não alcança o `ghcr.io` ou se você mudou o código. Precisa de Podman ou Docker e de um registry de onde o cluster possa baixar a imagem. O Go não é necessário: a compilação ocorre dentro do container.

```sh
export IMG=quay.io/SEU_USUARIO/netpol-operator:v0.7.0
make docker-build docker-push IMG=$IMG CONTAINER_TOOL=podman
make deploy-openshift IMG=$IMG KUBECTL=oc
```

### Se o pod ficar em `ImagePullBackOff`

O cluster não conseguiu baixar a imagem. Veja o motivo com `oc -n netpol-operator-system describe pod`. Com `unauthorized` ou `denied`, a imagem está privada: torne-a pública no registry ou dê a credencial à conta do operador e recrie o pod. No `ghcr.io`, a senha é um token pessoal clássico só com `read:packages`:

```sh
read -rsp 'Token: ' TOKEN; echo
oc -n netpol-operator-system create secret docker-registry imagem-netpol \
  --docker-server=ghcr.io --docker-username=SEU_USUARIO --docker-password="$TOKEN"
oc -n netpol-operator-system secrets link netpol-operator-controller-manager imagem-netpol --for=pull
oc -n netpol-operator-system delete pod -l control-plane=controller-manager
```

## 2. Escolha onde aplicar o perfil padrão

A instalação já traz o perfil `isolamento-padrao`, em simulação (`mode: DryRun`) e sem namespaces. Inclua um namespace de teste nele:

```sh
oc create namespace teste-netpol
oc patch npp isolamento-padrao --type=merge -p '{"spec":{"namespaces":["teste-netpol"]}}'
```

Enquanto ele estiver em simulação, nada é alterado no cluster. O que cada regra faz está nos comentários de [isolamento-padrao.yaml](../config/samples/isolamento-padrao.yaml).

Se o perfil não existir, alguém o apagou ou a versão é anterior à 0.7.0. Crie-o com `oc apply -f https://raw.githubusercontent.com/luizfao/netpol-operator/main/config/samples/isolamento-padrao.yaml`.

## 3. Veja o que seria feito

```sh
oc get npp isolamento-padrao -o jsonpath='{.status.namespaces}'
```

```json
[{"message":"criaria 2, atualizaria 0 e removeria 0 policies","name":"teste-netpol","state":"DryRun"}]
```

## 4. Confira e aplique

Abra a interface e veja, na página do perfil, a situação em cada namespace e a aba **Policies neste cluster**, com os IPs já calculados:

```sh
echo "https://$(oc -n netpol-operator-system get route netpol-operator-ui -o jsonpath='{.spec.host}')"
```

Se estiver certo, mude para `Enforce` na interface ou pela linha de comando:

```sh
oc patch npp isolamento-padrao --type=merge -p '{"spec":{"mode":"Enforce"}}'
oc -n teste-netpol get networkpolicy
```

```
NAME                        POD-SELECTOR
isolamento-padrao.entrada   <none>
isolamento-padrao.saida     <none>
```

## 5. Desfaça

Retirar o namespace da lista remove as policies dele:

```sh
oc patch npp isolamento-padrao --type=merge -p '{"spec":{"namespaces":[]}}'
```

A seguir: [criar seus próprios perfis](uso.md) e [acompanhar o que eles bloqueiam](efetividade.md).
