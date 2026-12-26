# netpol-operator

Operador para OpenShift que aplica NetworkPolicies a partir de perfis. O perfil reúne as policies e a lista de namespaces em que elas valem. O operador as cria, desfaz alterações manuais e as remove quando o namespace sai da lista. Os namespaces das aplicações não são alterados.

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
- **Controla quem altera.** Só administradores mudam NetworkPolicies; os demais usuários veem as dos seus namespaces.

## Documentação

| Para | Leia |
|---|---|
| Instalar e aplicar o primeiro perfil | [Quickstart](docs/quickstart.md) |
| Criar perfis, usar a interface e resolver problemas | [Guia de uso](docs/uso.md) |
| Consultar os campos do perfil, permissões e opções de instalação | [Configuração](docs/configuracao.md) |
| Descobrir o tráfego de um namespace e gerar as policies | [Descoberta de tráfego](docs/descoberta.md) |
| Ver quem alterou o quê e guardar os registros | [Auditoria](docs/auditoria.md) |
| Entender por que o operador é assim | [Decisões](docs/decisoes/README.md) |
| Proteger a instalação e conhecer os limites | [Segurança](docs/seguranca.md) |
| Alterar o código | [Desenvolvimento](docs/desenvolvimento.md) |

## Situação

Versão 0.2.2, API `v1alpha1`: os campos ainda podem mudar. O que mudou em cada versão está em [Versões](CHANGELOG.md).

O operador foi testado em um cluster Kubernetes comum, com policies bloqueando tráfego de verdade, mas **ainda não em um cluster OpenShift**. Faltam validar lá o login na interface, a descoberta de IPs, o webhook da auditoria e a descoberta de tráfego. Comece com perfis em `DryRun`.

## Licença

[Apache 2.0](LICENSE). O PatternFly e as fontes usados na interface têm [licenças próprias](internal/ui/static/vendor/LICENSES.txt).
