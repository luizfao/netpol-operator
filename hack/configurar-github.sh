#!/usr/bin/env bash
# Aplica as configurações do repositório no GitHub: proteção da main e das tags, busca de segredos,
# Dependabot e CodeQL. Precisa do gh, com o login de um administrador. Pode ser repetido.
set -euo pipefail
cd "$(dirname "$0")/.."
repo=${1:-luizfao/netpol-operator}
falhas=0
aplicar() {
  local nome=$1; shift
  if saida=$("$@" 2>&1 >/dev/null); then echo "ok     $nome"; else echo "FALHOU $nome: $saida"; falhas=1; fi
}

for arquivo in .github/rulesets/*.json; do
  nome=$(sed -n 's/^  "name": "\(.*\)",$/\1/p' "$arquivo")
  id=$(gh api "repos/$repo/rulesets" --jq ".[] | select(.name == \"$nome\") | .id")
  if [ -n "$id" ]; then
    aplicar "$nome" gh api -X PUT "repos/$repo/rulesets/$id" --input "$arquivo"
  else
    aplicar "$nome" gh api -X POST "repos/$repo/rulesets" --input "$arquivo"
  fi
done

aplicar "Alertas do Dependabot" gh api -X PUT "repos/$repo/vulnerability-alerts"
aplicar "Correções de segurança do Dependabot" gh api -X PUT "repos/$repo/automated-security-fixes"
aplicar "Busca de segredos, com bloqueio no push" gh api -X PATCH "repos/$repo" --input - <<'JSON'
{"security_and_analysis": {"secret_scanning": {"status": "enabled"}, "secret_scanning_push_protection": {"status": "enabled"}}}
JSON
aplicar "Análise do código (CodeQL)" gh api -X PATCH "repos/$repo/code-scanning/default-setup" -f state=configured
aplicar "Token do Actions só de leitura por padrão" gh api -X PUT "repos/$repo/actions/permissions/workflow" \
  -f default_workflow_permissions=read -F can_approve_pull_request_reviews=false
aplicar "Descrição, e apagar o branch depois do merge" gh api -X PATCH "repos/$repo" -F delete_branch_on_merge=true \
  -f description="Operador OpenShift que aplica NetworkPolicies a partir de perfis, com interface web, testes e auditoria"
aplicar "Tópicos" gh api -X PUT "repos/$repo/topics" --input - <<'JSON'
{"names": ["openshift", "kubernetes", "operator", "networkpolicy", "ovn-kubernetes", "security", "golang"]}
JSON
exit $falhas
