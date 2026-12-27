# 0014: As policies do operador só mudam pelo perfil

2026-12-25. Aceita. Complementa a [0009](0009-delegar-por-namespace.md).

## Contexto

O operador reconhece as policies dele pelo dono (`ownerReference`) e pelos labels. Quem tem acesso por namespace pode criar as próprias policies, mas não deve alterar as de um perfil, nem a identificação delas.

## Decisão

- A trava recusa criar, alterar ou apagar uma policy com a identificação do operador para quem não edita perfis. Ela confere a policy antes e depois da mudança.
- O operador restaura a policy quando a mesma versão do perfil já estava `Applied` no namespace. Isso cobre as instalações sem a trava.

## Consequências

- `Conflict` continua protegendo a policy que já existia antes de o perfil chegar ao namespace.
- Mantenha a trava instalada: ela vale em qualquer estado do perfil.
