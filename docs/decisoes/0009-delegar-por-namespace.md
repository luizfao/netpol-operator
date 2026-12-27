# 0009: Delegar NetworkPolicies por namespace

2026-12-25. Aceita. Complementa a [0005](0005-controle-de-acesso.md).

## Contexto

Na 0005, só quem edita perfis altera NetworkPolicies. Isso obriga a escolher entre dar a um grupo a gestão de rede do cluster inteiro ou não dar nada. O administrador precisa poder liberar grupos ou roles também em namespaces específicos.

## Decisão

A trava aceita ainda quem tem o verbo `manage` em `networkpolicies.netpol.luizfao.github.io` no namespace. O ClusterRole `netpol-operator-namespace-editor` reúne essa permissão e as de NetworkPolicy, e a concessão é um RoleBinding comum.

O verbo é próprio porque `edit` e `admin` já incluem os verbos comuns de NetworkPolicy, e a trava não teria como distinguir quem foi autorizado.

Perfis continuam restritos ao papel `netpol-operator-admin`: eles valem para o cluster inteiro, e o RBAC não limita quais namespaces um perfil pode citar.

## Consequências

- Um administrador de namespace não consegue conceder o acesso a si mesmo: o Kubernetes impede atribuir uma permissão que a pessoa não tem.
- Quem recebe o acesso decide o que mais o namespace libera, porque as policies se somam.
- A concessão é feita por `oc` ou pelo console, não pela interface. Para fazê-la, o operador precisaria do poder de atribuir permissões.
