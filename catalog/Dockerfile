# Catálogo do OLM. O opm e o grpc_health_probe vêm das releases oficiais: hack/catalog-tools.sh os
# baixa e confere. O OLM executa o grpc_health_probe para saber se o pod está pronto.
FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
USER 1001:0
COPY opm grpc_health_probe /bin/
COPY configs /configs
# O cache pronto evita gerá-lo a cada início do pod. No OpenShift o usuário é aleatório, no grupo 0.
RUN ["/bin/opm", "serve", "/configs", "--cache-dir=/tmp/cache", "--cache-only"]
ENTRYPOINT ["/bin/opm"]
CMD ["serve", "/configs", "--cache-dir=/tmp/cache"]
LABEL operators.operatorframework.io.index.configs.v1=/configs
