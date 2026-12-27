# Auditoria

O operador registra quem alterou perfis, NetworkPolicies e acessos, por qual caminho, quando e o que mudou. A tela **Segurança > Auditoria** mostra os registros, com filtros, comparação entre antes e depois e exportação.

## O que é registrado

| Origem | O que entra | Usuário |
|---|---|---|
| Interface | Criar, alterar e excluir perfis, mudar a lista de namespaces, pedir e apagar testes de policies, iniciar, parar, apagar e exportar coletas de tráfego, ligar e desligar o monitoramento de bloqueios, exportar a auditoria e tentativas sem permissão | Quem está na interface, com grupos e endereço |
| Operador | Cada NetworkPolicy que ele cria, altera ou apaga, com o perfil que motivou e se foi para desfazer uma mudança feita por fora, e o monitoramento que um teste liga ou desliga | `netpol-operator` |
| `oc`, console ou GitOps | Alterações em perfis, NetworkPolicies e testes, e a concessão ou retirada de papéis `netpol-operator-*` | Quem o kube-apiserver autenticou, com grupos |
| Sem autoria conhecida | Diferenças encontradas ao comparar o cluster com o último registro, a cada 10 segundos | Não identificado |
| Auditoria | Início, ponto de partida e limpeza dos registros antigos | |

A comparação encontra o que mudou com o operador parado, desde que haja volume. Ela também cobre as travas de NetworkPolicies, de pods de teste e do monitoramento nos testes, a que limita o operador nos namespaces e o próprio webhook da auditoria: se alguém os desligar, aparece um registro.

### Complete com a auditoria do OpenShift

Esta auditoria trata do operador e das NetworkPolicies. A do OpenShift traz todos os pedidos feitos à API, com o usuário, inclusive os recusados, as leituras e as mudanças em papéis e travas. Em uma investigação, use as duas:

```sh
oc adm node-logs --role=master --path=kube-apiserver/audit.log | grep networkpolicies
```

## Guardar os registros

Os registros ficam em um volume de 5 GiB, na StorageClass padrão do cluster. Em uma [instalação sem volume](configuracao.md#armazenamento), só os mais novos (até 32 MB) ficam em memória e se perdem quando o operador reinicia. A tela avisa.

O tamanho e a StorageClass ficam em [pvc.yaml](../config/storage/pvc.yaml). Os registros ficam por 365 dias; mude com `--audit-retention-days`. Nada é apagado por falta de espaço: se o volume encher, a tela mostra o erro, e os registros continuam saindo nos logs e são gravados quando houver espaço.

### Enviar para fora do cluster

Cada registro sai também na saída padrão do container `manager`, uma linha JSON por evento. Os logs do operador vão para a saída de erros, então dá para separar os dois. Encaminhe esses logs com o OpenShift Logging para o seu SIEM.

> [!IMPORTANT]
> Faça isso em produção, em um destino que os administradores do cluster não possam alterar.

## Quem pode ver

`cluster-admin` e `netpol-operator-admin` veem a auditoria. Para dar acesso só de leitura a quem investiga:

```sh
oc adm policy add-cluster-role-to-group netpol-operator-auditor time-de-seguranca
```

Para que os administradores de rede não a vejam, retire a regra `auditevents` de [admin_role.yaml](../config/ui/admin_role.yaml).

## Investigar

Na tela, o menu **⋮** exporta o que estiver filtrado:

- **JSON**: as linhas originais, completas e com os hashes.
- **CSV**: um resumo para planilhas, sem o conteúdo das policies.

Exemplo: tudo o que mudou em um namespace, com `jq`:

```sh
jq -r 'select(.object.namespace == "loja-web") | [.time, .actor.user, .action, .object.name] | @tsv' auditoria.jsonl
```

| Campo | Conteúdo |
|---|---|
| `seq`, `time` | Número sequencial e data em UTC |
| `source` | `interface`, `operador`, `api`, `observado` ou `sistema` |
| `action` | `create`, `update`, `delete`, `request` (tentativa recusada) ou `audit.*` |
| `result` | `success`, `denied` ou `error` |
| `actor` | `user`, `groups` e `origin`. Em `origin`, considere só os últimos endereços, incluídos pelo router e pelo proxy. |
| `object` | `kind`, `namespace` e `name` |
| `profile`, `message` | Perfil envolvido e explicação |
| `before`, `after` | Labels, ownerReferences e spec. Acima de 64 KB, só o tamanho e o hash. |
| `state` | Hash do objeto depois da ação |
| `hash`, `prev` | Hash deste registro e do anterior |

Como ler alguns casos:

- **Um registro `api` seguido de um `observado` no mesmo objeto**: vale o que está no `observado`, que é o estado lido do cluster.
- **Um registro `operador` do tipo `update` logo depois de outro usuário**: o operador desfez a alteração. O `before` mostra como ela era.
- **Um registro `observado` sozinho**: o operador viu a mudança, mas não o autor. Procure o autor na auditoria do OpenShift, no intervalo entre esse registro e o anterior.

### Conferir a integridade

Cada registro guarda o hash do anterior. Editar, retirar ou reordenar linhas quebra a sequência, e a tela avisa quando o operador reinicia. Para conferir um arquivo do volume sem o operador:

```sh
python3 - audit-2026-12-25.jsonl <<'PY'
import hashlib, json, sys
prev = None
for n, line in enumerate(open(sys.argv[1], encoding="utf-8"), 1):
    e = json.loads(line)
    ok = hashlib.sha256(("{" + line.rstrip("\n")[75:]).encode()).hexdigest() == e["hash"]
    if not ok or (prev and e.get("prev") != prev):
        sys.exit(f"quebra na linha {n}")
    prev = e["hash"]
print("sequência íntegra")
PY
```

Uma exportação com filtros pula registros, então nela só o hash de cada linha confere. Compare também com a cópia externa.
