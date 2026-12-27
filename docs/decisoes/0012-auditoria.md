# 0012: Auditoria própria, em arquivos encadeados por hash

2026-12-25. Aceita.

## Contexto

Luiz pediu que as ações fiquem em uma base de auditoria que possa ser vista e processada em uma investigação. As alterações chegam por três caminhos: a interface, o próprio operador e a API do cluster (`oc`, console, GitOps). Na interface, quem grava é a conta do operador, então a auditoria do OpenShift não mostra o usuário real.

## Decisão

- **Interface e operador** registram as próprias ações.
- **Um webhook de admissão** registra o que vem da API, com o usuário autenticado. Ele usa `failurePolicy: Ignore` e nunca recusa: se o operador cair, o cluster continua funcionando.
- **Uma comparação periódica** entre o cluster e o último estado registrado cobre as falhas do webhook. O que ela encontra entra sem autoria.
- Os registros são **arquivos JSON Lines**, um por dia, em um volume opcional. Cada linha leva o hash da anterior.
- Tudo sai também na **saída padrão**, para a coleta de logs do cluster.
- Ver a auditoria exige uma permissão própria (`auditevents`), para separar quem investiga de quem administra.
- Falhar em registrar não impede a ação. Bloquear mudanças de rede porque um disco encheu poderia agravar um incidente.

## Alternativas

- **Só a auditoria do OpenShift**: é a fonte mais completa, mas exige acesso aos nós e atribui à conta do operador o que foi feito na interface. Continua como complemento.
- **Banco de dados (SQLite, PostgreSQL)**: consultas melhores, com mais uma dependência ou serviço para manter. O volume de eventos é baixo, e JSON Lines é lido por `jq` e por qualquer SIEM.
- **Recursos no etcd**: dispensaria o volume, mas carregaria o etcd, e um administrador os apagaria com um comando.
- **Webhook com `failurePolicy: Fail`**: não perderia nenhum autor, mas a queda do operador impediria mudar NetworkPolicies no cluster inteiro.

## Consequências

- Uma NetworkPolicy limita quem alcança o webhook, e a comparação confere os registros com o estado do cluster.
- Os hashes complementam a cópia externa dos registros, que continua necessária em produção.
- Com volume, o operador roda com uma réplica e a estratégia `Recreate`. Há alguns segundos sem webhook a cada atualização.
- A instalação passa a depender do certificado que o OpenShift emite para o webhook.
