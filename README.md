# netpol-operator

Operador para OpenShift que aplica NetworkPolicies a partir de perfis. O perfil reúne as policies e a lista de namespaces em que elas valem. O operador as cria, desfaz alterações manuais e as remove quando o namespace sai da lista. Os namespaces das aplicações não são alterados, a não ser que você ligue o monitoramento de bloqueios, que usa uma anotação.

![Animação em sete passos: a descoberta sugere um perfil, o administrador confere e aplica, o operador cria as NetworkPolicies nos namespaces do perfil, o tráfego não liberado é bloqueado, uma alteração feita por fora é desfeita, um teste confere o resultado, e a efetividade e a auditoria mostram o que aconteceu.](docs/imagens/visao-geral.svg)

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

O que ele faz além de copiar policies:

- **Descobre os IPs do cluster.** O mesmo perfil serve em qualquer cluster, e as regras se atualizam quando os nós mudam.
- **Tem interface web.** Ela monta regras a partir dos Services e namespaces existentes e mostra o resultado antes de aplicar.
- **Protege os namespaces de sistema.** Um `openshift-*` só recebe policies se o perfil o liberar pelo nome.
- **Não aplica pela metade.** Se uma policy do perfil for inválida, nada muda no namespace.
- **Audita.** Registra quem alterou o quê, pela interface, por `oc` ou pelo próprio operador, e exporta para investigação.
- **Testa o que aplicou.** Conexões reais mostram se o tráfego segue as policies em vigor.
- **Mede a efetividade.** Um painel mostra quanto do cluster está protegido, o que foi bloqueado e o que mudou desde a instalação.
- **Controla quem altera.** Só administradores mudam NetworkPolicies; os demais usuários veem as dos seus namespaces.

## Documentação

| Para | Leia |
|---|---|
| Instalar pela tela de operadores do OpenShift | [Instalar pelo catálogo](docs/catalogo.md) |
| Instalar pela linha de comando e aplicar o primeiro perfil | [Quickstart](docs/quickstart.md) |
| Criar perfis, usar a interface e resolver problemas | [Guia de uso](docs/uso.md) |
| Consultar os campos do perfil, permissões e opções de instalação | [Configuração](docs/configuracao.md) |
| Descobrir o tráfego de um namespace e gerar as policies | [Descoberta de tráfego](docs/descoberta.md) |
| Ver o que as policies protegem e bloqueiam | [Efetividade](docs/efetividade.md) |
| Ver quem alterou o quê e guardar os registros | [Auditoria](docs/auditoria.md) |
| Entender por que o operador é assim | [Decisões](docs/decisoes/README.md) |
| Proteger a instalação | [Segurança](docs/seguranca.md) |
| Alterar o código | [Desenvolvimento](docs/desenvolvimento.md) |

## Outros operadores

Só a [descoberta de tráfego](docs/descoberta.md), que é opcional, precisa de outro operador: o [Network Observability](https://docs.redhat.com/pt-br/documentation/openshift_container_platform/4.22/html/network_observability/installing-network-observability-operators), da Red Hat. Todo o resto funciona sem ele.

## Situação

Versão 0.6.1, API `v1alpha1`: os campos ainda podem mudar. O que mudou em cada versão está em [Versões](CHANGELOG.md).

O operador foi testado no OpenShift 4.20.49, com OVN-Kubernetes: isolamento, interface, auditoria, monitoramento dos bloqueios, [descoberta de tráfego](docs/descoberta.md) e [instalação pelo catálogo](docs/catalogo.md) (versão 0.5.2). Ainda **não foi testado** aplicando policies em namespaces de sistema nem em outras versões do OpenShift. Comece com perfis em `DryRun`.

## Licença

[Apache 2.0](LICENSE). O PatternFly e as fontes usados na interface têm [licenças próprias](internal/ui/static/vendor/LICENSES.txt).
