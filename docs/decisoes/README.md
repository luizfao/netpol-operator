# Decisões

Cada arquivo registra uma decisão, o motivo e o que se perde com ela. Para mudar uma decisão, crie um registro novo e marque o antigo como substituído.

| Nº | Decisão | Situação |
|---|---|---|
| [0001](0001-operador-proprio-em-go.md) | Construir um operador próprio, em Go com Operator SDK, sem Kyverno | Aceita |
| [0002](0002-perfil-e-anotacao.md) | Perfil como recurso de cluster, ativado por anotação no namespace | Substituída em parte pela 0008 |
| [0003](0003-ips-descobertos-pelo-operador.md) | O operador descobre os IPs do cluster | Aceita |
| [0004](0004-namespaces-de-sistema.md) | Namespaces de sistema exigem liberação explícita | Aceita |
| [0005](0005-controle-de-acesso.md) | Controle de acesso com RBAC e ValidatingAdmissionPolicy | Aceita |
| [0006](0006-interface-no-operador.md) | Interface embutida no operador, com o RBAC de quem a usa | Aceita |
| [0007](0007-aplicacao-por-namespace.md) | Validar tudo antes de alterar um namespace | Aceita |
| [0008](0008-namespaces-no-perfil.md) | O perfil lista os namespaces em que vale | Aceita |
| [0009](0009-delegar-por-namespace.md) | Delegar NetworkPolicies por namespace | Aceita |
| [0010](0010-visual-do-openshift.md) | Visual do console do OpenShift, com o CSS do PatternFly | Aceita |
| [0011](0011-testes-com-trafego-real.md) | Testar as policies com conexões reais | Aceita |
| [0012](0012-auditoria.md) | Auditoria própria, em arquivos encadeados por hash | Aceita |
| [0013](0013-descoberta-de-trafego.md) | Descoberta de tráfego pelo Network Observability | Aceita |
| [0014](0014-policies-do-operador.md) | As policies do operador só mudam pelo perfil | Aceita |
| [0015](0015-licenca-apache.md) | Licença Apache 2.0 | Aceita |
| [0016](0016-efetividade.md) | Medir a efetividade pelo log do OVN e pelo estado do cluster | Aceita |
| [0017](0017-imagem-no-ghcr.md) | Publicar a imagem no ghcr.io pelo GitHub Actions | Aceita |
| [0018](0018-monitoramento-nos-testes.md) | Trocar o monitoramento durante um teste | Aceita |
| [0019](0019-volume-por-padrao.md) | Instalar com volume por padrão | Aceita |
| [0020](0020-catalogo-olm.md) | Catálogo próprio do OLM, com um instalador separado | Aceita |
| [0021](0021-porta-da-api.md) | Fechar a porta da API em qualquer IP externo | Aceita |
| [0022](0022-rede-do-operador.md) | O namespace do operador começa isolado | Aceita |
| [0023](0023-conferir-antes-de-aplicar.md) | Mostrar o que muda antes de aplicar, e ajuda sem consultar a internet | Aceita |
| [0024](0024-perfil-padrao.md) | A instalação já traz um perfil padrão | Aceita |
| [0025](0025-testes-da-interface.md) | Testar a interface no navegador, com a API de verdade | Aceita |
