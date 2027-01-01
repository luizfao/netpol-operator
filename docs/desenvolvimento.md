# Desenvolvimento

O projeto segue a estrutura do [Operator SDK](https://sdk.operatorframework.io/) para Go.

| Diretório | Conteúdo |
|---|---|
| `api/v1alpha1` | Tipos do `NetworkPolicyProfile` e do `NetworkPolicyTest` |
| `internal/profile` | Regras do perfil: seleção de namespaces e geração das policies. `default.yaml` é o perfil que a instalação cria; mude junto o de `config/samples`. |
| `internal/cluster` | Descoberta de IPs e cálculo de `clusterEgress` |
| `internal/controller` | Reconciliação |
| `internal/nettest` | Cálculo do esperado e conexões dos [testes de policies](uso.md#testar-as-policies) |
| `internal/ui` | API e páginas da interface, sem etapa de build ([como criar telas](interface.md)) |
| `internal/discovery` | Recebimento, coleta e exportação da [descoberta de tráfego](descoberta.md) |
| `internal/audit` | Registro, webhook e comparação da [auditoria](auditoria.md) |
| `internal/effectiveness` | Cobertura e leitura do log do OVN do [painel de efetividade](efetividade.md) |
| `internal/version` | Versão gravada no binário |
| `internal/install` | [Instalador do catálogo](catalogo.md): cria o operador conforme as opções. `manifests.yaml` é gerado por `make operand`. |
| `config/olm`, `config/manifests` | O que vai no pacote do OLM, com os textos do formulário |
| `config/operand` | O que o instalador cria |
| `test/ui` | [Testes da interface](interface.md#testar) no navegador, com um cluster fictício |
| `catalog` | Versões do catálogo e a imagem dele |
| `config/openshift` | Instalação completa no OpenShift, sem volume (`STORAGE=false`) |
| `config/openshift-storage` | A mesma, com volume (`config/storage`). É a instalação padrão. |
| `config/openshift-discovery` | A instalação completa com a descoberta de tráfego (`config/discovery`) |
| `config/openshift-discovery-storage` | A mesma, com volume. É o padrão de `make deploy-openshift-discovery`. |
| `config/audit` | Webhook, papel e NetworkPolicy da auditoria |
| `config/admission` | Trava de NetworkPolicies |
| `config/tests` | Permissões dos testes de policies e as travas dos pods e do monitoramento |
| `config/effectiveness` | Permissões do painel de efetividade e trava das anotações |

## Comandos

```sh
make test                 # testes com kube-apiserver e etcd reais (envtest)
make test-ui              # interface no Chromium (precisa de Node.js)
make lint
make vuln                 # vulnerabilidades conhecidas no Go e nas dependências
make manifests generate   # depois de mudar api/, config/ ou os marcadores +kubebuilder
make bundle               # gera e valida o pacote do OLM em bundle/
```

O `make deploy-openshift` instala os manifestos como estão em `config/`, sem gerá-los de novo.

A versão que a tela de ajuda mostra é gravada no binário por `--build-arg VERSION=…`. O `make docker-build` usa a do `Makefile`, e o GitHub Actions, a da tag. Sem ela, a tela diz que é uma imagem de desenvolvimento e aponta para a documentação da `main`.

Para rodar o operador e a interface na sua máquina, contra o cluster do contexto atual:

```sh
make install
go run ./cmd --ui-bind-address=127.0.0.1:8090 --ui-insecure-no-auth
```

A interface fica em http://127.0.0.1:8090. Sem login, ela age com as permissões do seu usuário no cluster. Fora do cluster, os nomes da API e das rotas são resolvidos pelo DNS da sua máquina, e o resultado pode diferir do operador instalado.

## Versões

A `main` só recebe versões prontas. Para mudar algo:

1. Crie um branch a partir da `main`.
2. Suba a versão no `Makefile`, no `README.md` e no `docs/quickstart.md`: o último número para correções, o do meio para funções novas.
3. Em `catalog/template.yaml`, acrescente a versão ao canal, com a anterior em `replaces`, e o pacote dela.
4. Descreva a mudança no [CHANGELOG.md](../CHANGELOG.md).
5. Com os testes do GitHub verdes, junte na `main` e crie a tag `vX.Y.Z` e a release.
6. Confira em **Actions** se o workflow **Image** publicou a imagem `ghcr.io/luizfao/netpol-operator:vX.Y.Z`, o pacote (`-bundle`) e o catálogo (`-catalog`). O resumo dele mostra o digest, para [fixar a imagem](seguranca.md#antes-de-usar-em-produção).

A `main` só muda por pull request, com os checks **Lint**, **Testes**, **E2E** e **govulncheck** verdes. Uma tag de versão não pode ser trocada nem apagada. Essas regras estão em [.github/rulesets](../.github/rulesets), e `hack/configurar-github.sh` as aplica com as outras configurações do repositório.

A tag precisa ser igual à versão do `Makefile`; se não for, o workflow falha sem publicar. A imagem é só para `amd64`.

## Convenções

- Um objeto novo em `config/` precisa de um componente em `internal/install/render.go`, ou os testes falham. Uma opção nova de instalação vai também para o `NetPolOperator` e para o CSV de `config/manifests/bases`.
- Siga as [regras de segurança para mudanças](seguranca.md#regras-para-mudanças).
- Uma decisão que muda a API, as permissões ou as dependências ganha um registro em [decisoes](decisoes/README.md).
- Código que altera o cluster ou atende uma ação do usuário registra o resultado com `audit.Recorder`.
- Mudou um campo, uma permissão ou uma opção? Atualize [configuracao.md](configuracao.md) no mesmo commit.
- Uma regra de NetworkPolicy sem destino (`to` vazio) libera tudo. Código que gera regras deve falhar em vez de devolver uma assim.
