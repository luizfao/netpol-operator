# 0011: Testar as policies com conexões reais

2026-12-25. Aceita.

## Contexto

Criar a policy certa não garante que o tráfego a siga: outra camada pode bloquear ou liberar, e um erro no YAML só aparece quando alguém tenta conectar. O ponto de partida foi o `testa_network_policy.sh` do [eap-hardening](https://github.com/luizfao/eap-hardening/tree/openshift/openshift/network-policy). Nele, o resultado esperado de cada grupo é informado por variável, e o script exige `cluster-admin`.

## Decisão

- O operador calcula o esperado a partir das NetworkPolicies em vigor, inclusive as que não foram criadas por ele, e o compara com conexões reais.
- As conexões saem de pods de teste, com a imagem do próprio operador. Outra imagem exigiria mais um mirror em clusters desconectados.
- Cada saída é repetida a partir de um namespace de controle, o do operador. Se o destino não responde nem de lá, o resultado é inconclusivo, não um acerto.
- O resultado volta pela mensagem de término do pod. Assim o operador não precisa de `pods/exec` nem de `pods/log`.
- O teste é um recurso (`NetworkPolicyTest`), o que permite usar RBAC, `oc` e a interface, e guarda o histórico.

## Segurança

Criar pods em qualquer namespace é uma permissão ampla. Por isso ela fica separada, em `config/tests`, e uma ValidatingAdmissionPolicy só deixa o operador criar pods de teste: sem token, sem volumes, sem variáveis, sem privilégios e só com o comando de teste. Ela também impede que ele apague outros pods.

## Consequências

- A entrada vinda do router e do monitoramento não é testada: exigiria executar comandos em pods da plataforma.
- AdminNetworkPolicy e EgressFirewall não entram no cálculo. Quando interferem, aparecem como divergência.
- A trava cita a conta do operador pelo nome. Quem mudar o namespace da instalação precisa ajustá-la.
