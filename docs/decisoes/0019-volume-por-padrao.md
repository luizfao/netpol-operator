# 0019: Instalar com volume por padrão

2026-12-26. Aceita. Substitui, na [0012](0012-auditoria.md), o volume opcional.

## Contexto

A auditoria, as coletas de tráfego e a primeira medição do painel se perdiam a cada reinício, a menos que a pessoa escolhesse a instalação com volume. Uma auditoria que some não serve para uma investigação. Luiz pediu que a instalação padrão guarde os dados no storage padrão do cluster e que não guardar seja a opção.

## Decisão

- `make deploy-openshift` e `make deploy-openshift-discovery` criam um volume de 5 GiB na StorageClass padrão.
- `STORAGE=false` instala sem volume.
- Sem uma StorageClass padrão, o `make` para antes de instalar e diz o que fazer. A alternativa seria instalar sem volume e avisar, mas quem não lesse o aviso descobriria a perda só depois.

## Consequências

- Com volume, a atualização usa a estratégia `Recreate`: o operador fica alguns segundos fora do ar.
- Se o volume não puder ser montado, o operador não sobe. As policies já aplicadas continuam valendo, mas deixam de ser restauradas.
- Quem atualiza uma instalação sem volume passa a ter um, a menos que use `STORAGE=false`.
- `oc apply -k config/openshift` continua sem volume. O equivalente à instalação padrão é `config/openshift-storage`.
