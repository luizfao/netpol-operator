# AGENTS.md

Para quem vai alterar este repositório, pessoa ou agente de código. Reúne o que costuma dar errado e aponta para o resto. Para usar o operador, leia o [README](README.md).

## O projeto

Operador para OpenShift, em Go com Operator SDK, que aplica NetworkPolicies a partir de perfis (`NetworkPolicyProfile`). Ele altera a rede do cluster inteiro, então **segurança vem antes de conveniência**: na dúvida entre falhar e liberar, falhe.

O mesmo binário tem três papéis: o operador; com o argumento `install`, o instalador do catálogo, que lê o `NetPolOperator` e cria o operador; e o programa que roda nos pods de teste (`internal/nettest`).

## Em toda mudança

1. **Teste.** Código novo ou corrigido vem com um teste que falha sem ele. `make test` e `make lint` passam antes do pull request. O que depende do OpenShift, confira em um cluster de teste ou diga no pull request que não foi testado.
2. **Garanta a segurança.** Siga as [regras para mudanças](docs/seguranca.md#regras-para-mudanças) e confira se a mudança amplia o que o operador, ou quem o usa, consegue ver ou alterar. Se ampliar, explique o motivo no pull request, sem descrever falhas.
3. **Documente no mesmo pull request.** Atualize o guia do que mudou para quem usa e o [CHANGELOG](CHANGELOG.md), e registre em [decisões](docs/decisoes/README.md) o que muda a API, as permissões ou as dependências.
4. **Separe o que é sensível.** O que mostra uma falha ou um ambiente real fica fora deste repositório: veja [Documentação sensível](#documentação-sensível).

## Leia antes de mudar

| Vai mexer em | Leia |
|---|---|
| Qualquer código, permissão ou manifesto | [Regras de segurança para mudanças](docs/seguranca.md#regras-para-mudanças) |
| Onde fica cada coisa, comandos e versões | [Desenvolvimento](docs/desenvolvimento.md) |
| API, permissões ou dependências | [Decisões](docs/decisoes/README.md): o motivo de cada escolha |
| Telas | [Interface](docs/interface.md) |
| Instalação, OLM ou opções do formulário | [Catálogo](docs/catalogo.md) e a decisão [0020](docs/decisoes/0020-catalogo-olm.md) |
| Descoberta de tráfego | [Descoberta](docs/descoberta.md) e a decisão [0013](docs/decisoes/0013-descoberta-de-trafego.md) |

Algumas ideias já foram avaliadas e recusadas, como usar Kyverno ([0001](docs/decisoes/0001-operador-proprio-em-go.md)) e escolher namespaces por label ([0008](docs/decisoes/0008-namespaces-no-perfil.md)). Para reabrir uma, comece por uma issue.

## Comandos

```sh
make test     # gera os manifestos, formata e roda os testes com kube-apiserver e etcd reais
make test-ui  # só se mudou a interface; precisa de Node.js e do Chromium (docs/interface.md#testar)
make lint
make vuln
make bundle   # só se mudou config/, api/ ou o instalador
```

- Precisa do Go da versão em [go.mod](go.mod). O `make` baixa as outras ferramentas para `bin/`. Não precisa de cluster.
- `make test` leva alguns minutos. Para repetir só um pacote depois dele:

  ```sh
  KUBEBUILDER_ASSETS="$(ls -d "$PWD"/bin/k8s/*/ | tail -1)" go test ./internal/profile/
  ```

- `make test-e2e` cria e apaga um cluster Kind. Precisa de Docker e do Kind; no pull request, o CI o roda.
- `make deploy-openshift`, `make install` e `make undeploy` agem no cluster do contexto atual do `oc`. Confira qual é antes, e só os rode com a autorização de quem administra o cluster: `make undeploy` apaga os perfis e, com eles, as policies.

## Arquivos gerados

Não os edite à mão. O CI recusa o pull request se estiverem desatualizados.

| Arquivo | Origem | Comando |
|---|---|---|
| `config/crd/bases/`, `config/rbac/role.yaml` | `api/` e os marcadores `+kubebuilder` | `make manifests` |
| `internal/install/manifests.yaml` | `config/operand` | `make manifests` |
| `api/v1alpha1/zz_generated.deepcopy.go` | `api/` | `make generate` |
| `internal/ui/static/vendor/patternfly-*` | `hack/patternfly` | `make patternfly` |

`bundle/` e `catalog/configs/` também são gerados e não entram no Git. `make deploy` e `make build-installer` alteram `config/manager/kustomization.yaml`: não inclua essa mudança no commit.

## O que mudar junto

| Mudança | Inclua também |
|---|---|
| Campo novo em um perfil | CRD, testes, [configuracao.md](docs/configuracao.md) e, se fizer sentido, a interface |
| Opção nova de instalação | `NetPolOperator`, `internal/install/render.go`, o formulário em `config/manifests/bases` e [catalogo.md](docs/catalogo.md#opções) |
| Regra do perfil padrão (`internal/profile/default.yaml`) | A mesma em `config/samples/isolamento-padrao.yaml`; um teste compara os dois |
| Objeto novo em `config/` | Um componente em `internal/install/render.go` |
| Permissão nova do operador | O motivo no pull request e, se amplia o que ele alcança, uma decisão |
| Rota nova na interface | A consulta ao RBAC do usuário e um teste com um usuário sem permissão |
| Tela ou comportamento da interface | Um teste em `test/ui` |
| Porta nova | Autenticação e uma regra em `config/openshift/networkpolicy.yaml` |
| Ação que altera o cluster | O registro com `audit.Recorder` |

## Armadilhas

- **`to` vazio libera tudo.** Uma regra de saída sem destino não bloqueia nada. Código que gera regras deve devolver erro no lugar dela.
- **O ClusterIP não serve em regras.** O OVN-Kubernetes avalia a policy depois de traduzi-lo para o pod. Use seletores e a porta do pod.
- **NetworkPolicies se somam.** Uma policy não fecha o que outra abriu.
- **O operador só altera policies que ele criou.** Uma policy de outra origem com o mesmo nome é `Conflict`.
- **O formulário do console** recolhe campos aninhados e não mostra campos com `anyOf`, como `Quantity`. Por isso as opções do `NetPolOperator` ficam no primeiro nível.
- **No OLM, `permissions` do pacote vale no cluster inteiro**, porque o operador se instala para todos os namespaces.
- **O teste usa Kubernetes, não OpenShift.** Rotas, OAuth, SCC e o log do OVN só se conferem em um OpenShift real. Se não testou lá, diga isso no pull request.

## Estilo

- Documentação, comentários, mensagens de erro, textos da interface e commits são em português. Nomes no código são em inglês.
- Comente o motivo, não o que a linha faz.
- Na documentação, frases curtas e diretas, com um exemplo que funcione. Não repita o que outra página já explica: aponte para ela.
- Só afirme que algo foi testado se foi, com a versão.
- Uma decisão nova vai em `docs/decisoes/`, com o próximo número, o contexto, as alternativas e o que se perde, e entra no índice. Não reescreva uma antiga: marque-a como substituída.

## Pull requests e versões

- Trabalhe em um branch e abra o pull request para a `main`, seguindo o [modelo](.github/pull_request_template.md). **Lint**, **Testes**, **E2E** e **govulncheck** precisam passar.
- Mudança no operador sobe a versão, nos passos de [Versões](docs/desenvolvimento.md#versões). Mudança só na documentação, não.
- Quem publica a release é o mantenedor. Não crie tags.
- Para deixar um teste verde, corrija a causa. Não o desligue nem afrouxe uma trava ou permissão.

## O que nunca vai para o repositório

O repositório é público, com as issues, os pull requests e os commits.

- **Falhas de segurança**, mesmo já corrigidas. Siga o [SECURITY.md](SECURITY.md). O texto público diz só o que mudou e o que o administrador precisa fazer.
- **Credenciais e dados de um cluster real**: tokens, nomes, domínios, IPs, usuários, capturas de tela. Nos exemplos, use nomes fictícios e as faixas de documentação, como `192.0.2.0/24`.

### Documentação sensível

Relatórios de segurança, limites conhecidos e resultados de testes em clusters reais ficam em um repositório privado do projeto. Se precisar consultá-lo ou acrescentar algo:

- Peça o acesso ao mantenedor e diga para quê. Se o pedido descreve uma falha, use o canal privado do [SECURITY.md](SECURITY.md), não uma issue.
- Sem o acesso, entregue o conteúdo ao mantenedor por esse mesmo canal.
- Não cite o nome, o endereço nem trechos dele em arquivos, issues, pull requests ou commits.
- Agente de código: não procure esse repositório nem tente acessá-lo por conta própria. Avise a pessoa com quem trabalha.
