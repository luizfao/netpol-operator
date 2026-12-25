# Quickstart

Ao final, um namespace de teste terá entrada e saída isoladas por um perfil.

## Antes de começar

- OpenShift 4.17 ou mais novo, com OVN-Kubernetes. A trava de NetworkPolicies usa ValidatingAdmissionPolicy, disponível a partir dessa versão.
- `oc` com um usuário `cluster-admin`.
- `make`, Go 1.26 ou mais novo, `openssl` e Podman ou Docker.
- Um registry em que você possa publicar a imagem e de onde o cluster possa baixá-la. Ainda não há imagem pública.

## 1. Instale

```sh
export IMG=quay.io/SEU_USUARIO/netpol-operator:v0.1.0
make docker-build docker-push IMG=$IMG CONTAINER_TOOL=podman
make deploy-openshift IMG=$IMG KUBECTL=oc
oc -n netpol-operator-system rollout status deployment/netpol-operator-controller-manager
```

> [!WARNING]
> A instalação ativa uma trava no cluster inteiro: a partir daí, só administradores criam, alteram ou apagam NetworkPolicies. Se times ou pipelines gerenciam as próprias policies, leia [Instalar sem a trava](configuracao.md#instalar-sem-a-trava) antes.

## 2. Crie um perfil em simulação

```sh
oc apply -f config/samples/isolamento-padrao.yaml
```

O exemplo vem com `mode: DryRun`: nada é alterado no cluster.

## 3. Anote um namespace

```sh
oc create namespace teste-netpol
oc annotate namespace teste-netpol netpol.luizfao.github.io/profile=isolamento-padrao
oc get npp isolamento-padrao -o jsonpath='{.status.namespaces}'
```

O status mostra o que seria feito:

```json
[{"message":"criaria 2, atualizaria 0 e removeria 0 policies","name":"teste-netpol","state":"DryRun"}]
```

## 4. Confira e aplique

Abra a interface e veja, no perfil, a aba **Policies neste cluster**, com os IPs já calculados:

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

Retirar a anotação remove as policies:

```sh
oc annotate namespace teste-netpol netpol.luizfao.github.io/profile-
```

A seguir: [criar seus próprios perfis](uso.md).
