# Efetividade das policies

A tela **Segurança > Efetividade** responde a três perguntas: quanto do cluster as NetworkPolicies protegem, o que elas bloquearam e o que mudou desde que o operador foi instalado.

Ela já vem na instalação do OpenShift. Vê o painel quem pode alterar as NetworkPolicies: `cluster-admin` e `netpol-operator-admin` veem o cluster todo, e quem tem `netpol-operator-namespace-editor` vê os seus namespaces.

## Monitorar um namespace

Ligue a chave **Monitorar** na linha do namespace. Para vários de uma vez, um administrador pode selecioná-los em **Namespaces** e clicar em **Ativar monitoramento**; com todos os selecionados já monitorados, o botão passa a ser **Desativar monitoramento**. A chave funciona com ou sem perfil e com ou sem NetworkPolicy. Clique no nome para ver os registros:

- quantos bloqueios houve em cada hora, nas últimas 24;
- quem tentou se conectar, com quem, em qual porta e por que foi barrado;
- o que passou, se você marcar **Registrar também o que é liberado**. Isso gera muito mais registros.

Um bloqueio pode levar alguns segundos para aparecer. Para parar, desligue a chave. Ligar e desligar fica registrado na [auditoria](auditoria.md).

> [!NOTE]
> Um namespace sem NetworkPolicy não tem o que registrar: nada é bloqueado nele, e o OVN só registra o que uma policy avalia. Com a chave já ligada, os registros começam quando a primeira policy for aplicada.

A chave põe no namespace a anotação do OVN-Kubernetes que liga o [log de NetworkPolicies](https://docs.redhat.com/en/documentation/openshift_container_platform/5.0/html/network_security/logging-network-security), e nada mais. O mesmo por linha de comando:

```sh
oc annotate namespace loja-web k8s.ovn.org/acl-logging='{"deny":"alert"}'                    # só bloqueios
oc annotate namespace loja-web k8s.ovn.org/acl-logging='{"deny":"alert","allow":"notice"}' --overwrite
oc annotate namespace loja-web k8s.ovn.org/acl-logging-                                      # desliga
```

Um [teste](uso.md#testar-as-policies) também pode ligar ou desligar o monitoramento só enquanto roda. Ele o devolve a como estava alguns segundos depois do fim, a menos que alguém o tenha mudado no meio. Dois testes que trocam o monitoramento do mesmo namespace rodam um depois do outro.

Se o namespace é mantido por GitOps, inclua a anotação no repositório. Senão, a ferramenta pode retirá-la.

## Ler os indicadores

| Indicador | O que significa |
|---|---|
| Entrada e saída protegidas | Pods de aplicação que só recebem, ou só enviam, o que uma policy libera. Um pod sem policy, ou com uma que libera tudo, conta como aberto. Pods em host network ficam de fora, porque não obedecem a policies. |
| Primeira medição | A cobertura quando o painel foi ligado pela primeira vez. É o "antes" da comparação. |
| Bloqueios | Registros do OVN nas últimas 24 horas, só dos namespaces monitorados |
| Alterações desfeitas | Vezes em que alguém mudou ou apagou uma policy de um perfil e o operador a restaurou, em 30 dias. Vem da auditoria, relida a cada minuto. |
| Policies mantidas | Policies que o operador criou e atualiza, e o número de perfis que as definem |
| Conexões testadas | O primeiro e o último [teste](uso.md#testar-as-policies) do namespace, com conexões reais |

Um bloqueio não é, por si só, um ataque. Pode ser um acesso legítimo que falta liberar. Se você não reconhece a origem, investigue.

"Protegida" quer dizer que existe um limite, não que ele seja estreito: uma policy que libera uma rede inteira ainda conta como proteção.

## Provar o antes e o depois

1. Antes de aplicar o perfil, rode um [teste](uso.md#testar-as-policies) no namespace. Ele mostra o que está aberto.
2. Aplique o perfil em `Enforce` e ligue o monitoramento.
3. Rode o teste outra vez. O painel mostra os dois resultados lado a lado.
4. Depois de alguns dias, veja os bloqueios e as alterações desfeitas.

A primeira medição só sobrevive a um reinício com o [volume](auditoria.md#guardar-os-registros), que a instalação padrão cria. Sem ele, ela é refeita e deixa de ser o "antes". As alterações desfeitas dependem do mesmo volume.

## Limites

- **O número de bloqueios é aproximado.** O OVN limita quantos registros faz por segundo em cada nó, e uma conexão barrada costuma gerar vários. Em uma investigação, não use o painel como única evidência.
- **Só as últimas 24 horas.** Os registros ficam na memória do operador. Depois de um reinício, ele relê o que ainda estiver nos logs dos nós. Para guardar por mais tempo, envie o log do OVN a um servidor externo com `policyAuditConfig`, na configuração de rede do cluster.
- **Até 2.000 conexões diferentes por namespace e 20.000 no total.** Além disso, os registros entram na soma, sem detalhe. A tela avisa.
- **Só OVN-Kubernetes**, a rede padrão do OpenShift.
- **AdminNetworkPolicy não aparece.** NetworkPolicy e EgressFirewall, sim.
- **Os nomes vêm dos IPs.** O log do OVN só traz IPs, e o operador os troca pelos nomes dos pods. Se o pod já não existe, a tela mostra o IP.
- **Nomes longos podem ficar de fora.** O OVN corta o nome da regra em 63 caracteres. Se não der para saber de qual namespace ele é, o registro não aparece.

A leitura foi conferida com o OVN-Kubernetes do OpenShift 4.20.

## Permissões

O operador recebe, em [config/effectiveness](../config/effectiveness):

| Permissão | Para quê |
|---|---|
| Listar pods no cluster | Calcular a cobertura e dar nome aos IPs |
| Ler os logs dos pods em `openshift-ovn-kubernetes` | Ler os bloqueios sem acessar os nós |
| Alterar namespaces | Pôr e tirar a anotação. A trava `netpol-operator-namespace-annotation` recusa qualquer outra mudança feita pela conta do operador. |

Para instalar sem o painel, ou em um cluster sem OVN-Kubernetes, veja [Configuração](configuracao.md#painel-de-efetividade).

## Resolver problemas

| Sintoma | O que verificar |
|---|---|
| O item **Efetividade** não aparece no menu | O operador precisa de `--enable-effectiveness` |
| A tela abre sem namespaces | O seu usuário não pode alterar as NetworkPolicies de nenhum. Peça o papel [`netpol-operator-namespace-editor`](configuracao.md#permissões). |
| "Nenhum pod do OVN-Kubernetes foi encontrado" | `oc get pods -n openshift-ovn-kubernetes -l app=ovnkube-node`. Sem resultado, o cluster usa outra rede. |
| Monitoramento ligado, com policy, e nenhum registro | Pode não ter havido bloqueio. Para provocar um, rode um teste em **Testes**. Depois confira no nó: `oc logs -n openshift-ovn-kubernetes POD -c ovn-acl-logging --tail=20` |
| A chave volta sozinha para desligada | Um teste com monitoramento terminou e a devolveu a como estava. Senão, outra ferramenta, como o GitOps, está retirando a anotação |
