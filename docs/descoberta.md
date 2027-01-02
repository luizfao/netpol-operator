# Descoberta de tráfego

Registra com quem um namespace se comunica e gera um perfil que bloqueia todo o resto. A coleta só observa: nada muda no namespace até você aplicar o perfil.

- [Instalar](#instalar)
- [Coletar](#coletar)
- [Gerar as policies](#gerar-as-policies)
- [Desinstalar](#desinstalar)
- [O que não aparece](#o-que-não-aparece)
- [Resolver problemas](#resolver-problemas)

> [!NOTE]
> Testada em 2026-12-27 no OpenShift 4.20.49, com o Network Observability 2.0.1: coleta, geração das policies e aplicação em um namespace de teste. Repetida em 2027-01-01 no 4.22.20, com uma versão de teste da 0.8.0 e as aplicações reiniciadas durante a coleta.

## Instalar

> [!IMPORTANT]
> A descoberta precisa de outro operador, o **Network Observability**, da Red Hat. [Instale-o pelo console](https://docs.redhat.com/pt-br/documentation/openshift_container_platform/4.22/html/network_observability/installing-network-observability-operators), na tela de operadores. O Loki não é necessário.

1. Ligue a descoberta no netpol-operator. Se você instalou pelo [catálogo](catalogo.md), marque **Descoberta de tráfego** no formulário ou use:

   ```sh
   oc patch netpoloperator cluster --type=merge -p '{"spec":{"trafficDiscovery":true}}'
   ```

   Se instalou pela linha de comando, use este comando no lugar de `make deploy-openshift`:

   ```sh
   make deploy-openshift-discovery IMG=<sua imagem>
   ```

   Nos dois casos é criado o token que protege o receptor, no Secret `netpol-operator-flows-token`.

2. Copie o certificado da CA de serviços para o namespace do Network Observability:

   ```sh
   oc create configmap netpol-operator-ca -n netobserv
   oc annotate configmap netpol-operator-ca -n netobserv service.beta.openshift.io/inject-cabundle=true
   ```

3. Leia o token:

   ```sh
   oc get secret netpol-operator-flows-token -n netpol-operator-system -o jsonpath='{.data.token}' | base64 -d
   ```

4. Ajuste o `FlowCollector`. Se ele já existe, acrescente só o que falta:

   ```yaml
   apiVersion: flows.netobserv.io/v1beta2
   kind: FlowCollector
   metadata:
     name: cluster
   spec:
     namespace: netobserv
     networkPolicy:
       additionalNamespaces: [netpol-operator-system] # sem isto, nada chega ao operador
     agent:
       type: eBPF
       ebpf:
         sampling: 1              # todas as conexões; o padrão, 50, perde as raras
         features: [DNSTracking]  # nomes DNS
     processor:
       filters: # só os namespaces que você vai coletar
       - query: SrcK8S_Namespace="loja" or DstK8S_Namespace="loja"
         outputTarget: Exporters
     loki:
       enable: false
     exporters:
     - type: OpenTelemetry
       openTelemetry:
         targetHost: netpol-operator-flows.netpol-operator-system.svc
         targetPort: 4318
         protocol: http
         headers:
           Authorization: Bearer TOKEN
         logs:
           enable: true
         metrics:
           enable: false
         tls:
           enable: true
           caCert:
             type: configmap
             name: netpol-operator-ca
             certFile: service-ca.crt
   ```

5. Troque `loja` pelos namespaces que vai coletar, ligados por `or`. Repita isso a cada coleta de um namespace novo.

> [!WARNING]
> Sem o filtro, parte das conexões se perde. O Network Observability envia ao operador por uma fila fixa de 2.048 registros e descarta, sem avisar, o que não cabe. No teste, com cerca de 1.000 registros por segundo, só 63% chegaram; com o filtro, todos. Uma conexão rara pode faltar, e a policy gerada a bloquearia. Mais réplicas do `flowlogs-pipeline` não resolvem.

> [!WARNING]
> Não use outro exportador OpenTelemetry de logs no mesmo `FlowCollector`. O Network Observability 2.0.1 mantém um só destino para os logs, e o operador pode ficar sem dados, sem nenhum erro.

> [!IMPORTANT]
> Trate a configuração e os logs do Network Observability como confidenciais: não dê leitura do `FlowCollector` nem do namespace `netobserv` a usuários comuns, e [troque o token](#trocar-o-token) depois de terminar as coletas. A porta 4318 do operador só aceita o namespace `netobserv`; se o seu `FlowCollector` usa outro, ajuste `flowCollectorNamespace` no formulário ou, na linha de comando, [network_policy.yaml](../config/discovery/network_policy.yaml).

> [!NOTE]
> `additionalNamespaces` libera a comunicação entre `netobserv` e `netpol-operator-system`. Não rode outras aplicações no namespace do operador.

### Trocar o token

Troque-o depois de terminar as coletas e sempre que o acesso ao Network Observability mudar de mãos. O operador passa a usar o novo em até dois minutos, sem reiniciar.

```sh
openssl rand -hex 32 | tr -d '\n' | oc create secret generic netpol-operator-flows-token -n netpol-operator-system \
  --from-file=token=/dev/stdin --dry-run=client -o yaml | oc replace -f -
```

Leia o token novo, como no passo 3, e atualize o cabeçalho no `FlowCollector`. Até lá, os envios são recusados com 401, e o que passar nesse tempo não é coletado.

`sampling: 1` aumenta o consumo do agente em todos os nós. Meça em um cluster de teste e volte ao valor anterior quando terminar as coletas.

### Guardar as coletas

As coletas ficam no mesmo volume da auditoria. Em uma [instalação sem volume](configuracao.md#armazenamento), um reinício do operador as apaga, e a tela avisa.

Uma coleta em andamento continua depois do reinício. O tráfego que passa enquanto o operador está fora do ar não é registrado.

## Coletar

Em **Descoberta de tráfego > Nova coleta**, escolha o namespace e a duração, de 1 hora a 30 dias. A lista se atualiza sozinha a cada 5 segundos. O Network Observability agrupa as conexões antes de enviar, então elas aparecem com alguns segundos de atraso.

Ao coletar de novo, você continua de onde parou ou começa do zero.

Escolha um período que inclua as rotinas raras, como fechamento de mês e backup. O que não acontecer durante a coleta ficará bloqueado.

Reinicie os pods da aplicação uma vez durante a coleta, para ela registrar também o que só acontece quando eles iniciam:

```sh
oc rollout restart deployment,statefulset -n NAMESPACE
```

Só vê uma coleta quem edita perfis ou tem o papel `netpol-operator-namespace-editor` no namespace. Iniciar, parar, apagar e exportar ficam na [auditoria](auditoria.md).

A coleta fica guardada até alguém apagá-la. Se o namespace for excluído e recriado com o mesmo nome, ela é descartada.

## Gerar as policies

1. Confira as conexões marcadas. As que ficaram **sem resposta** vêm desmarcadas: o destino recusou, ou algo já as bloqueava.
   As de **sentido incerto** também vêm desmarcadas: a coleta não viu o início delas, e não se sabe quem as iniciou. Continue a coleta e espere conexões novas. Se elas não vierem, reinicie os pods.
   Os **acessos repetidos, sem o nome do pod**, ficam fora da lista, em um resumo abaixo dela. Aparecem quando um pod é criado ou apagado durante a coleta, e não exigem nada: o mesmo acesso já está na lista.
2. Clique em **Gerar policies** e leia os avisos.
3. **Abrir como perfil** leva o resultado ao editor. O perfil começa em simulação. Quem não edita perfis copia o YAML e aplica com `oc`.
4. Salve, confira o status e mude o modo para **Aplicar**.
5. Reinicie os pods da aplicação de novo, com o mesmo comando, e confira se ela funciona. Assim, todas as conexões já começam com as policies.

O perfil `descoberta-<namespace>` tem uma policy que bloqueia tudo e uma por workload com o que ele usa:

| Outro lado | Regra |
|---|---|
| Pod ou Service do cluster | Namespace, labels e porta do pod |
| API ou rotas do cluster | `clusterEgress`, que acompanha as mudanças de IP |
| Destino na rede dos nós, como um DaemonSet em host network | Os IPs vistos na coleta. Se foram mais de 10, os de todos os nós, com um aviso. |
| DNS do cluster | Liberado para todo workload que se conecta a algo, mesmo sem uma consulta vista, com um aviso. Não é acrescentado se você desmarcar a consulta vista. |
| Entrada pela rede dos nós, como as sondas e o router em host network | O grupo `host-network` do OpenShift |
| Fora do cluster | O IP exato |

Os labels que mudam a cada versão ou execução, como `pod-template-hash` e `version`, ficam fora dos seletores. Se você mudar os labels de um workload durante a coleta, espere mais de 5 minutos, com tráfego, antes de gerar as policies.

> [!WARNING]
> NetworkPolicy não aceita nomes DNS. Se um serviço externo troca de IP, a regra gerada deixa de valer. Para esses casos, troque o IP pela rede do fornecedor ou use `ExternalNetworks`.

## Desinstalar

1. Desligue a descoberta no operador. Se você instalou pelo [catálogo](catalogo.md), desmarque a opção no `NetPolOperator` `cluster`; só o Secret do token sobra, e você pode apagá-lo:

   ```sh
   oc patch netpoloperator cluster --type=merge -p '{"spec":{"trafficDiscovery":false}}'
   oc delete secret netpol-operator-flows-token -n netpol-operator-system
   ```

   Se instalou pela linha de comando, volte à instalação sem descoberta com `make deploy-openshift` e apague o que sobra:

   ```sh
   oc delete service,networkpolicy netpol-operator-flows -n netpol-operator-system
   oc delete secret netpol-operator-flows-token netpol-operator-flows-tls -n netpol-operator-system
   oc delete clusterrole,clusterrolebinding netpol-operator-discovery
   ```

2. Se ninguém mais usa o Network Observability, apague o `FlowCollector` antes de remover o operador dele. A versão 2.0.1 deixa `netobserv-plugin-static` em `spec.plugins` de `consoles.operator/cluster`: retire só esse item.

## O que não aparece

- **URIs.** O Network Observability não as registra.
- **Nomes DNS longos.** Ele corta os que passam de 30 caracteres e descarta o último pedaço incompleto: `cloudresourcemanager.googleapis.com` vira `cloudresourcemanager`. O IP aparece sem nome, e a tela de geração avisa.
- **Parte dos nomes DNS.** No teste, a maioria das respostas de DNS veio sem o nome, sem causa conhecida. Um nome consultado poucas vezes pode não aparecer.
- **O que passa durante um reinício do operador**, que leva cerca de 30 segundos.
- **ICMP**, que NetworkPolicy não expressa. O `ping` para de funcionar com o perfil aplicado.
- **Pods em host network**, que não obedecem a NetworkPolicies.

Cada namespace guarda até 5.000 conexões e 2.000 nomes. Todas as coletas juntas guardam até 100.000 conexões e nomes. Ao atingir um limite, a tela avisa.

## Resolver problemas

| Sintoma | Verifique |
|---|---|
| "Nenhum dado recebido ainda" | `networkPolicy.additionalNamespaces`, os namespaces do filtro, o exportador no `FlowCollector` e os logs dos pods `flowlogs-pipeline`, em `netobserv`. Confira também se há outro exportador OpenTelemetry |
| Erro 401 nos logs do `flowlogs-pipeline` | O token no cabeçalho `Authorization`, com `Bearer ` na frente |
| Erro de certificado | O ConfigMap `netpol-operator-ca`, que precisa ter a chave `service-ca.crt` |
| `context deadline exceeded` nos logs do `flowlogs-pipeline` | `networkPolicy.additionalNamespaces` no `FlowCollector` |
| Nenhum nome DNS | `DNSTracking` em `spec.agent.ebpf.features` |
| "IP interno do cluster sem pod ou Service conhecido" | O pod não existia quando o tráfego foi lido, e a coleta não tem o mesmo acesso com o nome dele. Espere a conexão se repetir ou inclua a regra à mão. |
| O operador não inicia depois de ligar a descoberta | O Secret do token existe e tem ao menos 32 caracteres |

Para trocar o token, apague o Secret, rode `make deploy-openshift-discovery` e atualize o `FlowCollector`. O operador lê o novo valor sem reiniciar.
