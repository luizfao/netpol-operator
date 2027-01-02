# Versões

O projeto usa [versionamento semântico](https://semver.org/lang/pt-BR/). Antes da 1.0, uma versão nova pode mudar campos do perfil; quando isso acontecer, estará descrito aqui.

## 0.8.0

### Interface

- **Visão geral é a tela inicial do administrador.** Ela resume o cluster, lista o que precisa de atenção e diz o próximo passo: descobrir o tráfego, escolher os namespaces, conferir a simulação, aplicar, testar e acompanhar os bloqueios.
- **Cada perfil tem uma página**, com a situação e o motivo em cada namespace, o que fazer em cada caso e o YAML. Ela se atualiza sozinha. O nome do perfil na lista abre essa página; para alterar, use **Editar perfil**.
- **Namespaces** começa pelas aplicações; para ver os da plataforma, mude o tipo. Dá para selecionar todos os da lista de uma vez, e os selecionados ficam à vista, mesmo os que o filtro esconde. O perfil e os botões ficam abaixo dos filtros.
- **Policies em uso** também começa pelas aplicações, com o mesmo filtro de tipo.
- Os filtros e a posição da lista continuam ao abrir um item e voltar.
- Quem usa o teclado continua de onde estava ao trocar de tela, fechar uma janela ou remover uma regra.

### Descoberta de tráfego

- Quando um pod é criado ou apagado durante a coleta, os acessos que chegam só com o IP e já estão na lista com o nome do pod ficam em um resumo abaixo dela. Antes, cada um era mais uma linha, não exportável. As policies geradas não mudam.
- O aviso de **sentido incerto** não afirma mais que a conexão já estava aberta quando a coleta começou: a coleta só não viu o início dela.

## 0.7.0

### Perfil padrão

- **A instalação já traz um perfil pronto.** O operador cria o `isolamento-padrao` na primeira vez que inicia, em simulação e sem namespaces: nada muda no cluster até você [escolher onde aplicá-lo](docs/quickstart.md#2-escolha-onde-aplicar-o-perfil-padrão). Ao atualizar, você também o recebe, uma vez.
- Se você editar ou apagar esse perfil, as atualizações respeitam a sua mudança. Se já tem um com o mesmo nome, ele fica como está.
- O operador ganha a permissão de criar ConfigMaps no próprio namespace e de ler o `netpol-operator-default-profile`, onde anota que o perfil já foi criado.

### Descoberta de tráfego

- O sentido de uma conexão longa vem dos Services e das portas que aceitaram conexões, tanto se ela já estava aberta quando a coleta começou quanto se começou durante a coleta. Sem essa informação, ela aparece como **sentido incerto**, desmarcada, até uma conexão nova esclarecer.
- O perfil gerado libera o DNS do cluster para todo workload que se conecta a algo, mesmo que a coleta não tenha visto uma consulta. Um aviso lista onde a regra foi acrescentada.
- O guia recomenda [reiniciar a aplicação](docs/descoberta.md#coletar) uma vez durante a coleta e outra depois de aplicar o perfil.
- Refaça as coletas feitas até a 0.6.1 com **Recomeçar do zero**: as conexões já gravadas não são corrigidas.

## 0.6.1

Revisão de todo o código, com mais testes. Atualize antes de fazer novas coletas de tráfego.

### Descoberta de tráfego

- Uma conexão que o destino recusou aparece como **sem resposta**, desmarcada, mesmo quando a recusa chega em um fluxo separado.
- A resposta de um pod acessado por um Service vale também quando a coleta viu o pod e o Service em fluxos diferentes.
- Os labels dos workloads são relidos durante a coleta. O perfil gerado usa os atuais.
- Um destino na rede dos nós visto em mais de 10 IPs gera uma regra com os IPs de todos os nós, e a tela avisa.
- Depois de um reinício do operador, as policies de uma coleta guardada são geradas com os dados atuais do cluster.
- Uma coleta não passa para um namespace recriado com o mesmo nome. Ela é descartada, e isso fica na [auditoria](docs/auditoria.md).

### Aplicação dos perfis

- Se a cota de NetworkPolicies do namespace não comporta o perfil inteiro, nada é aplicado e o status explica. O operador ganha a permissão de listar `resourcequotas`.
- O operador tenta de novo a cada 5 minutos quando um namespace está em `Error`, e não só em `Conflict`.

### Instalação e testes de policies

- O instalador do catálogo exige um [namespace só para o operador](docs/catalogo.md#resolver-problemas).
- Os pods de teste só usam a [imagem do operador](docs/configuracao.md#testes-de-policies).

## 0.6.0

### Novidades

- **A interface mostra o que muda antes de aplicar.** Salvar, aplicar, retirar ou excluir um perfil lista os namespaces afetados e só grava depois da confirmação. Se outra pessoa alterar o perfil nesse meio-tempo, nada é gravado.
- **Tela de ajuda**, no botão **?**, com a versão instalada, os recursos ligados e os links da documentação dessa versão.
- O editor avisa ao sair com alterações não salvas.
- Uma tela que não carrega mostra o motivo e o botão **Tentar de novo**.

### Segurança

- **O namespace do operador começa isolado.** O operador só se conecta ao DNS, à API do cluster e ao login do OpenShift; o instalador, só ao DNS e à API; e qualquer outro pod fica sem rede. Antes de atualizar, [confira as portas da API e do login](docs/configuracao.md#rede-do-operador): se não forem a 6443 e a 443, libere-as.
- A opção **Restringir a saída do operador** libera a saída dele, para clusters com outra rede.

### Correções

- A auditoria confere direto na API antes de registrar uma alteração sem autor. Se o operador perdesse a conexão por alguns segundos, ela podia registrar uma exclusão que não houve.
- O instalador consegue registrar eventos.

## 0.5.2

- **Segurança: atualize se instalou pelo catálogo.** A trava de NetworkPolicies e a dos testes ficaram mais restritas nessa instalação. Não há nada a configurar.
- **A instalação pelo catálogo parava em `InstallFailed` por cima de uma instalação feita pela linha de comando.** O instalador não conseguia assumir a conta de serviço do operador que já existia. Se a sua está parada, atualize para esta versão e ela continua sozinha.

## 0.5.1

- **A instalação pelo catálogo não funcionava na 0.5.0.** Faltava na imagem do catálogo o programa que o OpenShift usa para saber se ela está pronta. Se você adicionou o catálogo da 0.5.0, apague o `CatalogSource` e [crie-o de novo](docs/catalogo.md#1-adicione-o-catálogo).
- A imagem do catálogo passa a ser testada antes de ser publicada.

O operador não mudou.

## 0.5.0

### Novidades

- **[Instalação pelo console do OpenShift](docs/catalogo.md)**, por um catálogo próprio. Um formulário oferece as opções: volume, trava, interface, auditoria, testes, painel, descoberta, recursos e imagem do proxy. Mudar uma opção depois atualiza a instalação.
- O formulário e o status avisam que a descoberta de tráfego precisa do [Network Observability](https://docs.redhat.com/pt-br/documentation/openshift_container_platform/4.22/html/network_observability/installing-network-observability-operators), com o link para instalá-lo. O aviso também está no README e no quickstart.
- A auditoria registra mudanças nas opções da instalação.

### Segurança

- **`ExternalNetworks` fecha a porta da API (6443) em qualquer IP.** Não é mais preciso informar o endereço público dela em `additionalCIDRs`. As policies já aplicadas são atualizadas quando o operador sobe.
- **`ExternalNetworks` bloqueia também os IPs públicos dos nós.**
- A instalação pelo catálogo usa uma conta separada, o instalador, com permissões próprias. Veja o que fazer [antes de usar em produção](docs/seguranca.md#antes-de-usar-em-produção).
- A interface só deixa criar e apagar testes quem tem essa permissão no cluster inteiro.
- A trava de NetworkPolicies ficou mais restrita. Um `TemplateInstance`, ou um template instanciado pelo console, não cria mais NetworkPolicies; use `oc process | oc apply`.
- A interface limita o tamanho dos perfis e os pedidos simultâneos de cada usuário. Um perfil aceita até 100 policies pela interface.
- A prévia e a conversão de YAML da interface exigem a permissão de editar perfis.
- O operador guarda em memória só os dados que usa dos objetos do cluster.
- O guia de segurança ganhou recomendações novas. Reveja [Antes de usar em produção](docs/seguranca.md#antes-de-usar-em-produção).

### Mudanças de comportamento

- Quem acessa a API de outro cluster precisa liberá-la com um `ipBlock`. Veja [Liberar destinos de saída](docs/uso.md#liberar-destinos-de-saída).
- O ping (ICMP) para fora do cluster deixa de passar em perfis com `ExternalNetworks`.

### Descoberta de tráfego

Correções do primeiro teste da [descoberta](docs/descoberta.md) em um cluster OpenShift, com o Network Observability 2.0.1.

- **O guia deixava a descoberta sem dados.** O Network Observability bloqueia, por padrão, o envio ao operador. O `FlowCollector` precisa de `networkPolicy.additionalNamespaces`.
- **O guia deixava parte das conexões se perder.** O `FlowCollector` precisa de um filtro com os namespaces da coleta. Se você já usa a descoberta, acrescente os dois campos e colete de novo.
- A geração de policies avisa quando um IP externo não tem nome DNS conhecido.
- As regras para o DNS do OpenShift liberam também TCP, usado quando a resposta não cabe em UDP.
- Os labels de versão dos produtos da Red Hat, como `rht.comp_ver`, ficam fora dos seletores. Antes, atualizar o Data Grid bloquearia o acesso a ele.
- Nomes internos cortados pela fonte não aparecem mais como nomes externos.

### Limitações

- O pacote foi validado com as ferramentas do OLM, e o instalador, contra um kube-apiserver. Falta testar esse caminho em um OpenShift real.

## 0.4.0

### Novidades

- **Ativar monitoramento** na tela Namespaces, para vários namespaces de uma vez. Quando todos os selecionados já são monitorados, o botão passa a desativar. Uma coluna mostra a situação de cada um.
- **Monitorar os bloqueios durante o teste**: um seletor na janela de teste liga ou desliga o monitoramento do namespace enquanto o teste roda. No fim, ele volta a como estava. Por YAML, use `spec.monitoring`.

### Mudança na instalação

- **A instalação padrão passa a guardar os dados em um volume** de 5 GiB, na StorageClass padrão do cluster. Para instalar sem volume, use [`STORAGE=false`](docs/configuracao.md#armazenamento). Quem atualiza uma instalação sem volume passa a ter um. `OVERLAY=config/openshift-storage` continua funcionando.

### Segurança

- Uma trava nova só deixa um teste trocar o monitoramento se quem o pediu puder alterar as NetworkPolicies do namespace.

## 0.3.2

Correções do primeiro teste em um cluster OpenShift, na versão 4.20.

- O painel de efetividade contava menos bloqueios do que o log do OVN. Ele descartava as linhas gravadas com a mesma data da anterior, e uma conexão registrada uma única vez podia nem aparecer.
- A mensagem de um teste recusado por causa dos labels explica o motivo e o que fazer.

## 0.3.1

- A imagem passa a ser publicada pelo GitHub em `ghcr.io/luizfao/netpol-operator` a cada tag de versão. Não é mais preciso gerar a própria para instalar.
- Instalar e desinstalar não exigem mais o Go.
- Corrigido o erro `short-name did not resolve to an alias` ao gerar a imagem com Podman.

## 0.3.0

### Novidades

- **[Painel de efetividade](docs/efetividade.md)**: quanto do cluster as policies protegem, desde a primeira medição, o que elas bloquearam, quantas alterações o operador desfez e o antes e o depois dos testes.
- **Monitoramento de bloqueios por namespace**, ligado e desligado por uma chave na interface, com ou sem perfil ou NetworkPolicy. Mostra quem tentou se conectar, com quem, em qual porta e por quê. Exige OVN-Kubernetes.
- A auditoria diz quando o operador mudou uma policy para desfazer uma alteração feita por fora.

### Segurança

- O operador passa a listar pods, ler os logs do OVN-Kubernetes e alterar namespaces. Uma trava nova só aceita que ele mude a anotação do log do OVN. Para instalar sem isso, veja [Configuração](docs/configuracao.md#painel-de-efetividade).

### Limitações

- A leitura dos bloqueios foi testada com linhas no formato documentado, não com um OVN-Kubernetes real.

## 0.2.2

- O projeto passa a ter uma licença, a [Apache 2.0](LICENSE). As licenças dos componentes de terceiros acompanham a interface.

## 0.2.1

- O Network Observability foi confirmado como fonte de dados da [descoberta de tráfego](docs/descoberta.md).
- Atualizado o postcss, usado só para gerar o CSS da interface.
- Atualizados o Go da imagem (1.27.5), a biblioteca do OTLP e as ferramentas de teste e de build.

## 0.2.0

Primeira versão numerada. Ainda não foi validada em um cluster OpenShift.

### Novidades

- **Perfis** aplicados aos namespaces listados neles, por nome ou padrão com `*`, com IPs do cluster calculados pelo operador e modo de simulação.
- **Interface web** com o visual do console do OpenShift e o login dele.
- **[Testes de policies](docs/uso.md#testar-as-policies)**: conexões reais mostram se o tráfego segue as NetworkPolicies em vigor.
- **[Auditoria](docs/auditoria.md)** de alterações, acessos concedidos e tentativas recusadas, com filtros, exportação e volume opcional.
- **[Descoberta de tráfego](docs/descoberta.md)**, opcional: registra com quem um namespace se comunica e gera as policies. Exige o Network Observability.
- **Controle de acesso**: gestão do cluster inteiro ou de um namespace, para grupos, usuários ou roles.

### Segurança

- Uma trava recusa alterações em NetworkPolicies por quem não recebeu acesso, e as policies de um perfil só mudam por ele.
- O operador só cria pods de teste, sem token, volumes ou privilégios.
- Uma NetworkPolicy limita quem alcança o próprio operador.
- O que configurar antes de usar em produção está em [Segurança](docs/seguranca.md).

### Limitações

- As regras calculadas cobrem só IPv4.
- A descoberta não mostra URIs, porque o Network Observability não as registra.
- A fonte de dados da descoberta, o Network Observability, ainda está em avaliação e pode mudar. A função vem desligada.
