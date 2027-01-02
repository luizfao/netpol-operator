# netpol-operator

[![Publicação da imagem](https://github.com/luizfao/netpol-operator/actions/workflows/image.yml/badge.svg)](https://github.com/luizfao/netpol-operator/actions/workflows/image.yml)
[![Testes](https://github.com/luizfao/netpol-operator/actions/workflows/test.yml/badge.svg?branch=main)](https://github.com/luizfao/netpol-operator/actions/workflows/test.yml)
[![Testes E2E](https://github.com/luizfao/netpol-operator/actions/workflows/test-e2e.yml/badge.svg?branch=main)](https://github.com/luizfao/netpol-operator/actions/workflows/test-e2e.yml)
[![Lint](https://github.com/luizfao/netpol-operator/actions/workflows/lint.yml/badge.svg?branch=main)](https://github.com/luizfao/netpol-operator/actions/workflows/lint.yml)
[![Vulnerabilidades](https://github.com/luizfao/netpol-operator/actions/workflows/vulnerabilities.yml/badge.svg?branch=main)](https://github.com/luizfao/netpol-operator/actions/workflows/vulnerabilities.yml)
[![Versão](https://img.shields.io/github/v/release/luizfao/netpol-operator?include_prereleases&sort=semver&label=vers%C3%A3o)](https://github.com/luizfao/netpol-operator/releases)
[![Imagem no ghcr.io](https://img.shields.io/badge/imagem-ghcr.io-blue)](https://github.com/luizfao/netpol-operator/pkgs/container/netpol-operator)

Operador para OpenShift que aplica NetworkPolicies a partir de perfis. O perfil reúne as policies e a lista de namespaces em que elas valem. O operador as cria, desfaz alterações manuais e as remove quando o namespace sai da lista. Os namespaces das aplicações não são alterados, a não ser que você ligue o monitoramento de bloqueios, que usa uma anotação.

![Animação em sete passos: a descoberta sugere um perfil, o administrador confere e aplica, o operador cria as NetworkPolicies nos namespaces do perfil, o tráfego não liberado é bloqueado, uma alteração feita por fora é desfeita, um teste confere o resultado, e a efetividade e a auditoria mostram o que aconteceu.](docs/imagens/visao-geral.svg)

## O que ele faz

- **Já vem com um exemplo pronto.** O perfil [`isolamento-padrao`](docs/uso.md#o-perfil-padrão) protege a entrada e a saída de rede. Escolha os namespaces, confira a simulação e aplique.
- **Cria NetworkPolicies sem complicação.** Use a interface web ou um YAML (CRD) para proteger um ou vários namespaces de uma vez. As redes e os IPs do cluster são [descobertos automaticamente](docs/configuracao.md#de-onde-vêm-os-ips).
- **Testa se a proteção funciona.** Nos namespaces que você escolher, [conexões reais](docs/uso.md#testar-as-policies) mostram se o tráfego segue as policies aplicadas.
- **Descobre o tráfego e sugere policies.** Ele [observa com quem a aplicação se comunica](docs/descoberta.md) e monta um perfil para você revisar. Este recurso é opcional e usa o operador Network Observability, da Red Hat.
- **Registra o que foi feito.** A [auditoria](docs/auditoria.md) guarda quem alterou o quê e quando, pela interface, por `oc` ou pelo próprio operador.
- **Mostra o resultado em um painel.** Veja [quanto do cluster está protegido](docs/efetividade.md), o que foi bloqueado e o que mudou desde a instalação.

## Instalar

Você precisa de:

- OpenShift 4.17 ou mais novo, com OVN-Kubernetes, e um usuário `cluster-admin`. Comece por um cluster de teste.
- Uma StorageClass padrão, para o volume de 5 GiB da auditoria. Sem ela, use `storage: false` no passo 2.
- Acesso do cluster a `ghcr.io` e `registry.redhat.io`.

> [!WARNING]
> A instalação ativa uma trava no cluster inteiro: a partir daí, só administradores criam, alteram ou apagam NetworkPolicies. Se times ou pipelines gerenciam as próprias policies, use `networkPolicyGuard: false` no passo 2 ou [dê o acesso a eles](docs/configuracao.md#dar-acesso-a-um-grupo).

Prefere o console, com as opções em um formulário? Siga [Instalar pelo catálogo](docs/catalogo.md) e volte ao passo 3. Pela linha de comando:

**1. Adicione o catálogo e instale o pacote.** Os dois arquivos estão em [catalog](catalog). As versões novas são instaladas sozinhas; em produção, [mude para a aprovação manual](docs/catalogo.md#atualizar).

```sh
oc apply -f https://raw.githubusercontent.com/luizfao/netpol-operator/main/catalog/catalogsource.yaml
oc apply -f https://raw.githubusercontent.com/luizfao/netpol-operator/main/catalog/subscription.yaml
oc -n netpol-operator-system wait subscription.operators.coreos.com/netpol-operator \
  --for=jsonpath='{.status.state}'=AtLatestKnown --timeout=10m
CSV=$(oc -n netpol-operator-system get subscription.operators.coreos.com/netpol-operator -o jsonpath='{.status.installedCSV}')
oc -n netpol-operator-system wait "clusterserviceversion/$CSV" \
  --for=jsonpath='{.status.phase}'=Succeeded --timeout=10m
```

**2. Crie o operador.** O pacote só traz o instalador; este recurso cria o resto. Sem `spec`, valem as opções padrão. [Veja todas](docs/catalogo.md#opções).

```sh
oc apply -f - <<'EOF'
apiVersion: netpol.luizfao.github.io/v1alpha1
kind: NetPolOperator
metadata:
  name: cluster
EOF
oc wait netpoloperator/cluster --for=condition=Available --timeout=10m
```

**3. Inclua um namespace no perfil padrão.** A instalação já traz o [`isolamento-padrao`](docs/uso.md#o-perfil-padrão), que isola a entrada e a saída. Ele vem em simulação e sem namespaces, então nada é aplicado ainda.

```sh
oc create namespace teste-netpol
oc patch npp isolamento-padrao --type=merge -p '{"spec":{"namespaces":["teste-netpol"]}}'
oc get npp isolamento-padrao -o jsonpath='{.status.namespaces}{"\n"}'
```

O resultado deve dizer `criaria 2, atualizaria 0 e removeria 0 policies`. Se vier vazio, repita o último comando em alguns segundos. Se o perfil não existir, a versão instalada é anterior à 0.7.0: crie-o com `oc apply -f https://raw.githubusercontent.com/luizfao/netpol-operator/main/config/samples/isolamento-padrao.yaml`.

**4. Confira na interface e aplique.** Entre com o login do OpenShift, abra o perfil e veja a aba **Policies neste cluster**, com os IPs já calculados.

```sh
oc get netpoloperator cluster -o jsonpath='{.status.url}{"\n"}'
```

Se estiver certo, mude o perfil para `Enforce`:

```sh
oc patch npp isolamento-padrao --type=merge -p '{"spec":{"mode":"Enforce"}}'
oc -n teste-netpol get networkpolicy
```

A lista mostra `isolamento-padrao.entrada` e `isolamento-padrao.saida`. O namespace está isolado.

**5. Desfaça o teste.** As policies saem com o namespace, e o perfil volta a como veio. Não o exclua: o operador não o cria de novo.

```sh
oc delete namespace teste-netpol
oc patch npp isolamento-padrao --type=merge -p '{"spec":{"mode":"DryRun","namespaces":[]}}'
```

A seguir: [crie os seus perfis](docs/uso.md), leia [o que configurar antes de usar em produção](docs/seguranca.md#antes-de-usar-em-produção) ou [remova o operador](docs/catalogo.md#remover). Se algo falhar na instalação, veja [Resolver problemas](docs/catalogo.md#resolver-problemas).

## Como é um perfil

```yaml
apiVersion: netpol.luizfao.github.io/v1alpha1
kind: NetworkPolicyProfile
metadata:
  name: isolamento-padrao
spec:
  namespaces: [loja-web, financeiro-*]
  policies:
  - name: saida
    spec:
      podSelector: {}
      policyTypes: [Egress]
    clusterEgress:
    - type: ExternalNetworks   # 0.0.0.0/0 menos pods, Services, nós e API deste cluster
```

## Documentação

| Para | Leia |
|---|---|
| Instalar pela tela de operadores do OpenShift | [Instalar pelo catálogo](docs/catalogo.md) |
| Instalar por manifestos, sem o catálogo, ou com uma imagem própria | [Quickstart por manifestos](docs/quickstart.md) |
| Criar perfis, usar a interface e resolver problemas | [Guia de uso](docs/uso.md) |
| Consultar os campos do perfil, permissões e opções de instalação | [Configuração](docs/configuracao.md) |
| Descobrir o tráfego de um namespace e gerar as policies | [Descoberta de tráfego](docs/descoberta.md) |
| Ver o resultado com aplicações reais, em uso normal e sob ataque | [Teste com aplicações reais](docs/teste-aplicacoes-reais.md) |
| Ver o que as policies protegem e bloqueiam | [Efetividade](docs/efetividade.md) |
| Ver quem alterou o quê e guardar os registros | [Auditoria](docs/auditoria.md) |
| Entender por que o operador é assim | [Decisões](docs/decisoes/README.md) |
| Proteger a instalação | [Segurança](docs/seguranca.md) |
| Alterar o código | [Desenvolvimento](docs/desenvolvimento.md) e [AGENTS.md](AGENTS.md) |

## Outros operadores

Só a [descoberta de tráfego](docs/descoberta.md), que é opcional, precisa de outro operador: o [Network Observability](https://docs.redhat.com/pt-br/documentation/openshift_container_platform/4.22/html/network_observability/installing-network-observability-operators), da Red Hat. Todo o resto funciona sem ele.

## Situação

Versão 0.8.0, API `v1alpha1`: os campos ainda podem mudar. O que mudou em cada versão está em [Versões](CHANGELOG.md).

O operador foi testado no OpenShift 4.20.49, com OVN-Kubernetes: isolamento, interface, auditoria, monitoramento dos bloqueios, [descoberta de tráfego](docs/descoberta.md) e [instalação pelo catálogo](docs/catalogo.md) (versão 0.5.2). Uma versão de teste da 0.8.0 foi instalada pelo formulário do console no 4.22.20, onde a interface e a descoberta também foram conferidas. Ainda **não foi testado** aplicando policies em namespaces de sistema nem em outras versões do OpenShift. Comece com perfis em `DryRun`.

## Licença

[Apache 2.0](LICENSE). O PatternFly e as fontes usados na interface têm [licenças próprias](internal/ui/static/vendor/LICENSES.txt).
