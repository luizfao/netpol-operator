# netpol-operator

Operador para OpenShift que aplica NetworkPolicies a partir de perfis. Você descreve um perfil uma vez e anota os namespaces que devem segui-lo; o operador cria as policies, desfaz alterações manuais e as remove quando a anotação sai.

```yaml
apiVersion: netpol.luizfao.github.io/v1alpha1
kind: NetworkPolicyProfile
metadata:
  name: isolamento-padrao
spec:
  policies:
  - name: saida
    spec:
      podSelector: {}
      policyTypes: [Egress]
    clusterEgress:
    - type: ExternalNetworks   # 0.0.0.0/0 menos pods, Services, nós e API deste cluster
```

```sh
oc annotate namespace minha-app netpol.luizfao.github.io/profile=isolamento-padrao
```

O que ele faz além de copiar policies:

- **Descobre os IPs do cluster.** O mesmo perfil serve em qualquer cluster, e as regras se atualizam quando os nós mudam.
- **Tem interface web.** Ela monta regras a partir dos Services e namespaces existentes e mostra o resultado antes de aplicar.
- **Protege os namespaces de sistema.** Um `openshift-*` só recebe policies se o perfil o liberar pelo nome.
- **Não aplica pela metade.** Se uma policy do perfil for inválida, nada muda no namespace.
- **Controla quem altera.** Só administradores mudam NetworkPolicies; os demais usuários veem as dos seus namespaces.

## Documentação

| Para | Leia |
|---|---|
| Instalar e aplicar o primeiro perfil | [Quickstart](docs/quickstart.md) |
| Criar perfis, usar a interface e resolver problemas | [Guia de uso](docs/uso.md) |
| Consultar os campos do perfil, permissões e opções de instalação | [Configuração](docs/configuracao.md) |
| Entender por que o operador é assim | [Decisões](docs/decisoes/README.md) |
| Alterar o código | [Desenvolvimento](docs/desenvolvimento.md) |

## Situação

Versão 0.1.0, API `v1alpha1`: os campos ainda podem mudar. O operador, as permissões e a interface foram testados com um kube-apiserver real, mas **ainda não em um cluster OpenShift**. Faltam validar lá o login pelo oauth-proxy, a descoberta de IPs e o efeito das policies no tráfego. Comece com perfis em `DryRun`.
