#!/usr/bin/env bash
# Sobe a imagem do catálogo como o OpenShift: usuário aleatório no grupo 0, sem privilégios, e o
# grpc_health_probe da própria imagem para saber se ela está pronta. Uso: test-catalog.sh IMAGEM
set -euo pipefail
docker=${CONTAINER_TOOL:-docker}
id=$("$docker" run -d --user 1000660000:0 --cap-drop ALL --security-opt no-new-privileges "$1")
trap '"$docker" rm -f "$id" >/dev/null' EXIT
for _ in $(seq 30); do
  if saida=$("$docker" exec "$id" grpc_health_probe -addr=:50051 2>&1); then
    echo "catálogo pronto: $saida"; exit 0
  fi
  sleep 1
done
echo "o catálogo não ficou pronto: $saida" >&2
"$docker" logs "$id" >&2
exit 1
