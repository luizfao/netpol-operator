# 0023: Mostrar o que muda antes de aplicar, e ajuda sem consultar a internet

2026-12-28. Aceita.

## Contexto

Aplicar ou retirar um perfil muda a rede de namespaces inteiros, e a interface gravava no primeiro clique. Padrões com `*` tornam difícil prever de cabeça quais namespaces entram. Luiz também pediu uma tela de ajuda com a versão instalada e a documentação.

## Decisão

- Antes de gravar, o servidor calcula quais namespaces ganham, atualizam ou perdem as policies, e a interface pede a confirmação. A escolha dos namespaces e o dono de cada policy usam as mesmas funções do controlador (`internal/profile`).
- O cálculo parte das policies que existem no cluster, não do status do perfil. Assim ele conta também as que um perfil em simulação já tinha aplicado.
- Incluir ou retirar namespaces leva a geração do perfil que foi conferida. Se outra pessoa o alterou nesse meio-tempo, nada é gravado.
- Perfil em simulação grava direto, porque não altera o cluster. Incluir um namespace de sistema sempre pede confirmação.
- A versão é gravada no binário quando a imagem é gerada e só vai para quem fez login. Os links da ajuda apontam para a documentação da mesma versão.

## Alternativas

- **Calcular no navegador**: repetiria as regras do controlador, e as duas cópias se afastariam.
- **Avisar que há versão nova**: o operador precisaria de saída para a internet, que ele não tem motivo para ter.
- **Embutir a documentação no binário**: funcionaria sem internet, mas aumentaria a imagem. O endereço aparece escrito, para abrir em outra máquina.

## Consequências

- Salvar um perfil faz dois pedidos a mais ao servidor: um valida e o outro calcula o que muda.
- O cálculo é o do momento da consulta. Um namespace criado depois da confirmação recebe as policies se casar com um padrão do perfil.
- Uma policy com o mesmo nome criada por fora ainda aparece como conflito só depois de gravar.
- Quem confirma precisa poder listar os namespaces do cluster, como o resto da interface de administração já exigia.
