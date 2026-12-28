#!/usr/bin/env bash
# Baixa para catalog/ os dois programas da imagem do catálogo e confere o SHA-256.
set -euo pipefail
cd "$(dirname "$0")/../catalog"
curl -fsSLo opm https://github.com/operator-framework/operator-registry/releases/download/v1.55.0/linux-amd64-opm
curl -fsSLo grpc_health_probe https://github.com/grpc-ecosystem/grpc-health-probe/releases/download/v0.4.43/grpc_health_probe-linux-amd64
sha256sum -c <<'SUMS'
eed05ce8d6c21bb4acf4683f270ea7fd69ecf492cb58459c5689575c80800921  opm
ce59ecf99a5c6763e575941a6d97fa52874d3112b88af68ee80b87ae24184371  grpc_health_probe
SUMS
chmod +x opm grpc_health_probe
