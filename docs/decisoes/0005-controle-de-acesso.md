# 0005: Controle de acesso com RBAC e ValidatingAdmissionPolicy

2026-12-25. Aceita. Complementada pela [0009](0009-delegar-por-namespace.md), que permite delegar por namespace.

## Contexto

Só administradores podem alterar o operador e as NetworkPolicies. Os demais usuários devem ver as policies dos namespaces a que têm acesso.

O RBAC resolve quase tudo: o papel `view` já permite ler NetworkPolicies, e perfis são recursos de cluster. A exceção é o papel `edit`, que permite criar e apagar NetworkPolicies no namespace. Como elas se somam, um usuário poderia abrir o que o perfil fechou, e o RBAC só concede permissões, nunca nega.

## Decisão

Uma ValidatingAdmissionPolicy recusa criar, alterar ou apagar NetworkPolicies para quem não pode alterar `networkpolicyprofiles`. A permissão de editar perfis passa a ser a única que define o administrador de rede.

As contas da plataforma ficam de fora, para não parar o garbage collector e os operadores da Red Hat. As demais contas de serviço seguem a mesma regra dos usuários.

Descartamos alterar o papel `edit`, porque a mudança afetaria o papel padrão do cluster inteiro, e um webhook próprio, porque a queda dele bloquearia NetworkPolicies no cluster.

## Consequências

- A regra roda no próprio kube-apiserver, sem componente extra.
- Exige OpenShift 4.17 ou mais novo.
- Vale para o cluster inteiro, inclusive namespaces sem perfil. Pipelines que criam NetworkPolicies precisam do papel `netpol-operator-admin`.
- É opcional: a instalação pode ser feita sem ela.
