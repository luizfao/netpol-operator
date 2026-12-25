# 0001: Operador próprio, em Go com Operator SDK, sem Kyverno

2026-12-25. Aceita.

## Contexto

Precisamos aplicar conjuntos de NetworkPolicies a grupos de namespaces, com IPs que variam por cluster, uma interface para criar as policies e controle de quem as altera. O operador será oferecido a outras pessoas.

Avaliamos o que já existe:

- **Namespace Configuration Operator** (redhat-cop): o mais parecido. Seleciona namespaces por anotação e aplica templates, mas não descobre IPs nem tem interface.
- **Kyverno**: [gera recursos e desfaz alterações manuais](https://kyverno.io/docs/policy-types/generating-policy/), e bloqueia operações na admissão. Não controla leitura, que é papel do RBAC.
- **AdminNetworkPolicy**: aplica regras a vários namespaces, mas a Red Hat não a suporta em `default`, `kube-system` e `openshift-*`.

## Decisão

Construir um operador próprio em Go com Operator SDK, sem depender do Kyverno.

O Kyverno cobriria a aplicação das policies e a trava de alterações. A descoberta de IPs e a interface continuariam por nossa conta, e quem usasse o operador teria de instalar e manter mais um componente.

## Consequências

- O operador só depende de recursos do OpenShift.
- Reconciliação, correção de alterações manuais e trava são código e testes nossos.
- Outras regras de governança, além de rede, ficam fora do escopo.
