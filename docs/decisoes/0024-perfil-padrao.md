# 0024: A instalação já traz um perfil padrão

2026-12-29. Aceita.

## Contexto

Quem instala o operador encontrava a tela de perfis vazia e precisava montar o primeiro ou aplicar um exemplo do repositório. Luiz pediu que a instalação já traga o perfil padrão criado.

## Decisão

- O operador cria o perfil `isolamento-padrao` na primeira vez que inicia. Assim a instalação pelo catálogo e a pela linha de comando se comportam igual.
- O perfil nasce em `DryRun`, sem namespaces e sem anotação. Ele não muda nada no cluster até um administrador escolher os namespaces e mudar o modo.
- As regras são as de [isolamento-padrao.yaml](../../config/samples/isolamento-padrao.yaml). Os IPs vêm de `clusterEgress`, então ele serve em qualquer cluster OpenShift.
- O operador o cria uma vez só. Depois disso o perfil é do administrador: uma atualização não desfaz a edição dele nem recria o que ele apagou. Se já existir um perfil com esse nome, ele fica como está.
- A marca de que ele já foi criado é o ConfigMap `netpol-operator-default-profile`, no namespace do operador. A criação fica na auditoria, como ação do operador.

## Alternativas

- **Pôr o perfil nos manifestos**: cada `oc apply` desfaria as edições do administrador e recriaria o perfil apagado. O pacote do OLM também não aceita um recurso do próprio CRD.
- **Criá-lo pelo instalador do catálogo**: não atenderia quem instala pela linha de comando.
- **Criá-lo valendo para `"*"`**: a instalação bloquearia tráfego sem ninguém ter conferido.
- **Uma opção para não criá-lo**: ele não tem efeito enquanto não for usado, e apagá-lo é definitivo.

## Consequências

- O operador ganha duas permissões, só no namespace dele: criar ConfigMaps e ler o que serve de marca.
- Quem atualiza de uma versão anterior também recebe o perfil, uma vez.
- Uma versão futura que melhore as regras do perfil padrão não altera o que já foi criado. A mudança vai no CHANGELOG, para o administrador decidir.
- Se os CRDs forem apagados e o namespace do operador não, a instalação seguinte não recria o perfil. Para isso, apague o ConfigMap.
