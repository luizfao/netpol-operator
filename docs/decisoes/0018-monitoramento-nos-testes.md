# 0018: Trocar o monitoramento durante um teste

2026-12-26. Aceita.

## Contexto

Luiz pediu um seletor, na janela de teste, para ligar ou desligar o monitoramento do namespace durante os testes. Ligado, ele mostra no painel o que o teste provocou. Desligado, evita que as conexões do teste se misturem aos bloqueios de verdade.

## Decisão

- O teste ganha o campo `spec.monitoring`. Quem faz a troca é o operador, e não a página, para o monitoramento voltar a como estava mesmo que a janela seja fechada.
- O valor anterior fica no status do teste **antes** de o namespace mudar. Um reinício do operador no meio não o perde.
- O operador só desfaz a troca se a anotação ainda tiver o valor que ele pôs. Se alguém a mudou durante o teste, vale essa mudança.
- O monitoramento ligado por um teste fica mais 15 segundos depois do fim, tempo para o operador ler o log do OVN.
- Dois testes que trocam o monitoramento do mesmo namespace rodam em sequência. Senão, o segundo guardaria como anterior o valor posto pelo primeiro.
- Trocar o monitoramento exige poder alterar as NetworkPolicies do namespace. A interface confere isso, e uma ValidatingAdmissionPolicy confere os testes criados por `oc`.

## Alternativas

- **Ligar pela página antes do teste e desligar depois**: se a página fosse fechada, o namespace ficaria monitorado, ou sem monitoramento, por tempo indeterminado.
- **Manter a troca depois do teste**: já é o que fazem a chave do painel e o botão em **Namespaces**.

## Consequências

- Com o monitoramento desligado, os bloqueios do namespace não são registrados enquanto o teste roda. A auditoria guarda quem pediu.
- Se o operador perder a permissão de alterar namespaces no meio de um teste, o teste fica preso até ela voltar.
