# 0020: Catálogo próprio do OLM, com um instalador separado

2026-12-27. Aceita.

## Contexto

Luiz quer instalar o operador pela tela de operadores do OpenShift, com todas as opções em um formulário, e escolheu um catálogo próprio em vez do catálogo da comunidade. No OpenShift 4.20:

- A tela **Install** é fixa. Opções próprias só cabem no formulário de um recurso, que o console oferece logo depois.
- O pacote do OLM não aceita ValidatingAdmissionPolicy nem Route.
- O Deployment do pacote não muda conforme as opções.

## Decisão

- O pacote traz um **instalador**, o mesmo binário com `manager install`, em um pod e uma conta próprios. Ele lê o `NetPolOperator` e cria o operador, a interface, as travas e as permissões das opções ligadas.
- Os manifestos dele são gerados de `config/`, os mesmos da linha de comando. Não há duas instalações para manter.
- **Os papéis vêm prontos no pacote.** O instalador só recebe `bind` neles, pelo nome. Assim, uma opção desligada não deixa a permissão com o operador, e o instalador não cria nem altera papéis.
- **As permissões do instalador no próprio namespace ficam fora do CSV.** O OLM transforma `permissions` em permissões do cluster inteiro quando o operador vale para todos os namespaces. O instalador se associa ao papel ao iniciar.
- **Uma trava a mais nos testes.** Criar testes continua restrito a quem edita perfis, qualquer que seja o papel que o OLM dê.
- Os campos ficam no primeiro nível, porque o formulário recolhe os aninhados.
- **O Network Observability não é instalado pelo formulário.** Para isso, o operador precisaria de permissão para instalar outros operadores, o que é poder demais. O formulário e o status trazem o link.
- O pacote aponta para as imagens por digest. O catálogo é publicado no `ghcr.io` a cada versão.

## Consequências

- Há dois pods em vez de um.
- O instalador abre exceções às [regras de segurança](../seguranca.md#regras-para-mudanças): cria Secrets, sem lê-los, e tem `bind`. Restrinja o acesso ao namespace dele aos administradores do cluster.
- Quem desinstala sem apagar o `NetPolOperator` deixa o operador rodando.
- As imagens do operador, do pacote e do catálogo precisam ser públicas.
