# 0015: Licença Apache 2.0

2026-12-26. Aceita.

## Contexto

O operador será oferecido para outras pessoas. Sem uma licença, ninguém tem permissão para usar, copiar ou alterar o código, mesmo com o repositório público. Os cabeçalhos criados pelo Operator SDK já citavam a Apache 2.0, mas o texto dela não estava no repositório.

## Decisão

- O projeto usa a [Apache 2.0](../../LICENSE), a mesma do Kubernetes e do Operator SDK. Ela permite uso comercial e alterações, e inclui uma concessão de patentes de quem contribui.
- O CSS do PatternFly (MIT) e as fontes da Red Hat (SIL OFL 1.1) mantêm as próprias licenças, em [LICENSES.txt](../../internal/ui/static/vendor/LICENSES.txt). O arquivo vai dentro do binário, junto com eles.

## Consequências

- Quem alterar o operador pode distribuí-lo sem publicar as mudanças.
- Um componente novo copiado para o repositório precisa ter uma licença compatível e entrar no `LICENSES.txt`.
