package discovery

import (
	"cmp"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"maps"
	"net/netip"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/cluster"
)

// Class é como uma conexão vira regra.
type Class string

const (
	// ClassPod: pods do cluster, por labels.
	ClassPod Class = "pod"
	// ClassAPI: a API do cluster, por clusterEgress.
	ClassAPI Class = "api"
	// ClassRoutes: rotas *.apps do cluster, por clusterEgress.
	ClassRoutes Class = "routes"
	// ClassNode: nós ou pods na rede do nó.
	ClassNode Class = "node"
	// ClassExternal: fora do cluster, por IP.
	ClassExternal Class = "external"
	// ClassUnknown: IP do cluster sem dono conhecido. Não vira regra.
	ClassUnknown Class = "unknown"
)

const (
	labelHostNetwork = "policy-group.network.openshift.io/host-network"
	maxTemplates     = 100 // limite do CRD
	manyClients      = 50
	dnsNamespace     = "openshift-dns"
)

// Row é uma conexão pronta para a tela.
type Row struct {
	ID string `json:"id"`
	Connection
	Class Class `json:"class"`
	// Service é o Service usado para chegar aos pods, quando se sabe.
	Service string `json:"service,omitempty"`
	// Problem explica por que a conexão não pode virar regra agora.
	Problem string `json:"problem,omitempty"`
	// Suggested diz se a conexão vem marcada para a exportação.
	Suggested bool `json:"suggested"`
	// Repeats é a linha que já mostra este acesso com o nome do pod, quando aqui ele chegou só com o IP.
	Repeats string `json:"repeats,omitempty"`

	addrs []string // IPs a liberar, no lugar dos labels
	port  int32    // porta do pod
}

// View é a coleta como a tela a mostra.
type View struct {
	Summary
	Rows []Row `json:"rows"`
	// UnmatchedNames são nomes consultados que não foram ligados a nenhum IP visto.
	UnmatchedNames []string `json:"unmatchedNames"`
}

// View classifica as conexões. facts pode ser nil: sem ele, a classificação é parcial.
func (c *Collection) View(facts *cluster.Facts) *View {
	if facts == nil {
		facts = &cluster.Facts{}
	}
	v := &View{Summary: c.Summary(), Rows: []Row{}, UnmatchedNames: []string{}}
	direct := map[string]int{}
	var viaService []Row
	named := map[string]bool{}
	for id, conn := range c.Connections {
		for _, n := range conn.Names {
			named[n] = true
		}
		r := Row{ID: id, Connection: *conn, port: conn.Port}
		c.classify(&r, facts)
		if conn.Peer.Kind == kindService {
			viaService = append(viaService, r)
			continue
		}
		v.Rows = append(v.Rows, r)
	}
	for i := range v.Rows {
		if v.Rows[i].Class == ClassPod {
			direct[v.Rows[i].ID] = i
		}
	}
	// A mesma chamada aparece duas vezes: para o Service, na saída, e para o pod, na chegada.
	for _, r := range viaService {
		covered := false
		if r.Class == ClassPod && r.Problem == "" {
			for _, i := range direct {
				d := &v.Rows[i]
				if d.Direction == r.Direction && d.Local == r.Local && d.Peer.Namespace == r.Peer.Namespace &&
					d.Protocol == r.Protocol && d.port == r.port && contains(c.labels(d.Peer), c.labels(r.Peer)) {
					d.Service, covered = r.Peer.Name, true
					// A resposta pode ter sido vista só em uma das duas.
					d.Answered = d.Answered || r.Answered
					d.Suggested = d.Problem == "" && (d.Suggested || r.Suggested)
				}
			}
		}
		if !covered {
			v.Rows = append(v.Rows, r)
		}
	}
	markRepeats(v.Rows)
	slices.SortFunc(v.Rows, func(a, b Row) int {
		return cmp.Or(cmp.Compare(a.Direction, b.Direction), cmp.Compare(a.Local.key(), b.Local.key()),
			cmp.Compare(a.Class, b.Class), cmp.Compare(a.Peer.key(), b.Peer.key()), cmp.Compare(a.ID, b.ID))
	})
	for n := range c.Names {
		if !named[n] && !cutFrom(n, facts.AppsDomain) {
			v.UnmatchedNames = append(v.UnmatchedNames, n)
		}
	}
	slices.Sort(v.UnmatchedNames)
	return v
}

// markRepeats acha as linhas que repetem um acesso já marcado. Quando um pod é criado ou apagado, parte
// do tráfego dele chega só com o IP. Nada passa de uma linha para a outra: o cluster pode dar o mesmo
// IP a outro pod, e o perfil liberaria um acesso que não é dele.
func markRepeats(rows []Row) {
	type access struct {
		dir   Direction
		local Workload
		proto corev1.Protocol
		port  int32
		ip    string
	}
	known := map[access]string{}
	for i := range rows {
		if r := &rows[i]; r.Class == ClassPod && r.Peer.Kind != kindService && r.Suggested {
			for _, ip := range r.IPs {
				known[access{r.Direction, r.Local, r.Protocol, r.Port, ip}] = r.ID
			}
		}
	}
	for i := range rows {
		r := &rows[i]
		if r.Class != ClassUnknown {
			continue
		}
		id := known[access{r.Direction, r.Local, r.Protocol, r.Port, r.Peer.Name}]
		if id == "" && r.Guess != nil {
			// O sentido pode estar trocado: sem o pod, não se sabe mais que a porta dele é de servidor.
			dir, port := Egress, r.Guess.Peer.Port()
			if r.Direction == Egress {
				dir, port = Ingress, r.Guess.Local.Port()
			}
			id = known[access{dir, r.Local, r.Protocol, int32(port), r.Peer.Name}]
		}
		if id != "" {
			r.Repeats = id
			r.Problem = "O pod deste IP foi criado ou apagado durante a coleta, e este acesso já aparece com o nome dele."
		}
	}
}

func (c *Collection) labels(w Workload) map[string]string {
	if t := c.Targets[w.key()]; t != nil {
		return t.Labels
	}
	return nil
}

// contains diz se have tem todos os pares de want, que não pode ser vazio.
func contains(have, want map[string]string) bool {
	for k, v := range want {
		if got, ok := have[k]; !ok || got != v {
			return false
		}
	}
	return len(want) > 0
}

func (c *Collection) classify(r *Row, f *cluster.Facts) {
	// Em UDP a falta de resposta é normal; em TCP, a conexão não chegou a existir.
	r.Suggested = (r.Answered || r.Protocol != corev1.ProtocolTCP) && r.Guess == nil
	defer func() { r.Suggested = r.Suggested && r.Problem == "" }()

	if local := c.Targets[r.Local.key()]; local == nil {
		r.Problem = "Os labels dos pods deste namespace ainda não foram lidos."
	} else if local.HostNetwork {
		r.Problem = "O pod usa a rede do nó, e NetworkPolicies não o alcançam."
	} else if len(local.Labels) == 0 {
		r.Problem = "Os pods não têm labels estáveis para selecioná-los."
	}

	target := c.Targets[r.Peer.key()]
	switch {
	case r.Peer.Kind == kindNode:
		r.Class, r.addrs = ClassNode, r.IPs
	case r.Peer.Kind == "":
		r.Class, r.addrs = ClassExternal, []string{r.Peer.Name}
		if within(r.Peer.Name, f.PodNetworks) || within(r.Peer.Name, f.ServiceNetworks) {
			r.Class = ClassUnknown
			r.Problem = cmp.Or(r.Problem, "IP interno do cluster sem pod ou Service conhecido.")
		} else if within(r.Peer.Name, []string{"169.254.0.0/16", "fe80::/10"}) {
			r.Problem = cmp.Or(r.Problem, "Endereço local do nó. Em nuvens, dá acesso às credenciais dele; "+
				"se for legítimo, libere-o à mão no perfil.")
		}
	case r.Peer.Kind == kindService && r.Peer.Namespace == metav1.NamespaceDefault && r.Peer.Name == "kubernetes":
		r.Class = ClassAPI
		return
	default:
		r.Class = ClassPod
		if target == nil {
			r.Problem = cmp.Or(r.Problem, "Os labels do outro lado ainda não foram lidos.")
			return
		}
		if r.Peer.Kind == kindService {
			port, ok := target.Ports[fmt.Sprintf("%d/%s", r.Port, r.Protocol)]
			if !ok {
				r.Problem = cmp.Or(r.Problem, "O Service não tinha endpoints para esta porta.")
			}
			r.port, r.addrs = port, target.Addrs
		}
		if target.HostNetwork {
			r.Class, r.addrs = ClassNode, r.hostAddrs(f)
		} else if len(r.addrs) > 0 {
			r.Class = ClassNode // Service sem pods selecionáveis: endpoints nos nós ou fora do cluster
		} else if len(target.Labels) == 0 {
			r.Problem = cmp.Or(r.Problem, "O outro lado não tem labels estáveis para selecioná-lo.")
		}
	}
	if r.Direction == Egress && len(r.addrs) > 0 {
		in := func(lists ...[]string) bool {
			all := slices.Concat(lists...)
			return !slices.ContainsFunc(r.addrs, func(a string) bool { return !slices.Contains(all, a) })
		}
		if r.port == f.APIPort && r.Protocol == corev1.ProtocolTCP && in(f.APIEndpoints, f.APIVIPs) {
			r.Class = ClassAPI
		} else if (r.port == 80 || r.port == 443) && r.Protocol == corev1.ProtocolTCP && in(f.IngressVIPs, f.AppsResolved) {
			r.Class = ClassRoutes
		}
	}
}

// hostAddrs são os IPs de um destino na rede dos nós. Quando a coleta não guardou todos, valem os
// de todos os nós, como em um DaemonSet.
func (r *Row) hostAddrs(f *cluster.Facts) []string {
	if !r.MoreIPs {
		return r.IPs
	}
	return slices.Concat(r.IPs, nodeIPs(f))
}

func nodeIPs(f *cluster.Facts) []string {
	var out []string
	for _, n := range f.Nodes {
		out = append(out, n.IPs...)
	}
	return out
}

func within(ip string, cidrs []string) bool {
	a, err := netip.ParseAddr(ip)
	return err == nil && slices.ContainsFunc(cidrs, func(c string) bool {
		p, err := netip.ParsePrefix(c)
		return err == nil && p.Contains(a)
	})
}

// Profile converte as conexões escolhidas em um perfil que bloqueia todo o resto do namespace.
// O perfil sai em simulação, e notes traz o que merece revisão.
func (c *Collection) Profile(facts *cluster.Facts, ids []string) (p *v1alpha1.NetworkPolicyProfile, notes []string, err error) {
	rows := map[string]Row{}
	unsure := 0
	for _, r := range c.View(facts).Rows {
		rows[r.ID] = r
		if r.Guess != nil && r.Problem == "" {
			unsure++
		}
	}
	if unsure > 0 {
		notes = append(notes, fmt.Sprintf("Não se sabe quem iniciou %d das conexões, porque a coleta não viu o início delas. "+
			"Elas vêm desmarcadas. Para esclarecer, continue a coleta e espere conexões novas. Se elas não vierem, reinicie os pods.", unsure))
	}
	groups := map[string]*v1alpha1.PolicyTemplate{}
	names := map[string]Workload{}
	clients := map[string]int{}
	nameless := map[string][]string{}
	for _, id := range slices.Compact(slices.Sorted(slices.Values(ids))) {
		r, ok := rows[id]
		if !ok {
			return nil, nil, fmt.Errorf("%w: uma das conexões escolhidas não existe mais; atualize a tela", ErrInvalid)
		}
		if r.Problem != "" {
			return nil, nil, fmt.Errorf("%w: %s para %s: %s", ErrInvalid, r.Local.Name, r.Peer.Name, r.Problem)
		}
		// Workloads com os mesmos labels recebem a mesma policy, porque o seletor não os separa.
		labels := c.labels(r.Local)
		raw, _ := json.Marshal(labels)
		t := groups[string(raw)]
		if t == nil {
			t = &v1alpha1.PolicyTemplate{Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: labels},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}}}
			groups[string(raw)] = t
			names[string(raw)] = r.Local
		}
		if err := c.add(t, &r, facts); err != nil {
			return nil, nil, err
		}
		if r.Class == ClassExternal && r.Direction == Ingress {
			clients[r.Local.Name]++
		}
		if r.Class == ClassNode && r.Peer.Kind == kindService {
			notes = append(notes, fmt.Sprintf("%s acessa o Service %s/%s, que não aponta para pods selecionáveis. Serão "+
				"liberados os IPs dos endpoints dele, definidos por quem administra esse namespace: %s.",
				r.Local.Name, r.Peer.Namespace, r.Peer.Name, strings.Join(r.addrs, ", ")))
		}
		if r.Class == ClassNode && r.Direction == Egress && r.MoreIPs {
			notes = append(notes, fmt.Sprintf("%s acessa %s, na rede dos nós, em mais de %d IPs. Serão liberados os IPs de "+
				"todos os nós de hoje, na porta %d: ao incluir um nó, atualize o perfil.", r.Local.Name, r.Peer.Name, maxIPs, r.port))
		}
		if r.Class == ClassExternal && r.Direction == Egress && len(r.Names) == 0 {
			nameless[r.Local.Name] = append(nameless[r.Local.Name], r.Peer.Name)
		}
		if r.Class == ClassExternal && len(r.Names) > 0 {
			notes = append(notes, fmt.Sprintf("%s acessa %s pelo IP %s. NetworkPolicy não aceita nomes: se o IP mudar, "+
				"o acesso será bloqueado.", r.Local.Name, strings.Join(r.Names, ", "), r.Peer.Name))
		}
	}
	if n := c.addDNS(groups, names, rows, ids, facts); n != "" {
		notes = append(notes, n)
	}
	for name, ips := range nameless {
		slices.Sort(ips)
		ips = slices.Compact(ips)
		notes = append(notes, fmt.Sprintf("%s acessa IPs externos cujo nome DNS não é conhecido: %s. Confira de quem são. "+
			"Se o serviço trocar de IP, o acesso será bloqueado.", name, strings.Join(ips, ", ")))
	}
	for name, n := range clients {
		if n > manyClients {
			notes = append(notes, fmt.Sprintf("%s recebe conexões de %d IPs externos. Considere liberar a rede deles, e não cada IP.", name, n))
		}
	}
	if len(groups)+1 > maxTemplates {
		return nil, nil, fmt.Errorf("%w: seriam %d policies, e um perfil aceita %d; exporte uma parte dos workloads por vez",
			ErrInvalid, len(groups)+1, maxTemplates)
	}

	p = &v1alpha1.NetworkPolicyProfile{ObjectMeta: metav1.ObjectMeta{Name: profileName(c.Namespace)}}
	p.Spec.Description = "Gerado da descoberta de tráfego do namespace " + c.Namespace
	p.Spec.Mode = v1alpha1.ModeDryRun
	p.Spec.Namespaces = []string{c.Namespace}
	// Bloqueia tudo, inclusive pods que não apareceram na coleta.
	p.Spec.Policies = []v1alpha1.PolicyTemplate{{Name: "bloqueio", Spec: networkingv1.NetworkPolicySpec{
		PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}}}}
	used := map[string]bool{"bloqueio": true}
	for _, k := range slices.SortedFunc(maps.Keys(groups), func(a, b string) int {
		return cmp.Or(cmp.Compare(names[a].key(), names[b].key()), cmp.Compare(a, b))
	}) {
		t := groups[k]
		t.Name = templateName(names[k].Name, used)
		p.Spec.Policies = append(p.Spec.Policies, *t)
	}
	slices.Sort(notes)
	return p, notes, nil
}

// add inclui a conexão na policy. Nunca cria uma regra sem destino, que liberaria tudo.
func (c *Collection) add(t *v1alpha1.PolicyTemplate, r *Row, facts *cluster.Facts) error {
	var peers []networkingv1.NetworkPolicyPeer
	switch r.Class {
	case ClassAPI, ClassRoutes:
		typ := v1alpha1.EgressAPIServer
		if r.Class == ClassRoutes {
			typ = v1alpha1.EgressRoutes
		}
		if !slices.ContainsFunc(t.ClusterEgress, func(e v1alpha1.ClusterEgress) bool { return e.Type == typ }) {
			t.ClusterEgress = append(t.ClusterEgress, v1alpha1.ClusterEgress{Type: typ})
		}
		return nil
	case ClassPod:
		peers = []networkingv1.NetworkPolicyPeer{{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{corev1.LabelMetadataName: r.Peer.Namespace}},
			PodSelector:       &metav1.LabelSelector{MatchLabels: c.labels(r.Peer)},
		}}
	case ClassNode, ClassExternal:
		if r.Direction == Ingress && r.Class == ClassNode && facts.OpenShift {
			// O tráfego da rede do nó chega com IPs que variam por nó; o OpenShift tem um label para ele.
			peers = []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{labelHostNetwork: ""}}}}
			break
		}
		addrs := r.addrs
		if r.Direction == Ingress && r.Class == ClassNode {
			addrs = slices.Concat(addrs, nodeIPs(facts))
		}
		for _, a := range slices.Compact(slices.Sorted(slices.Values(addrs))) {
			ip, err := netip.ParseAddr(a)
			if err != nil {
				return fmt.Errorf("%w: IP inválido na coleta: %q", ErrInvalid, a)
			}
			peers = append(peers, networkingv1.NetworkPolicyPeer{
				IPBlock: &networkingv1.IPBlock{CIDR: netip.PrefixFrom(ip, ip.BitLen()).String()}})
		}
	}
	if len(peers) == 0 || r.port <= 0 {
		return fmt.Errorf("%w: não há como expressar a conexão de %s com %s", ErrInvalid, r.Local.Name, r.Peer.Name)
	}
	proto, port := r.Protocol, intstr.FromInt32(r.port)
	ports := []networkingv1.NetworkPolicyPort{{Protocol: &proto, Port: &port}}
	if r.Direction == Egress && r.Class == ClassPod && r.Peer.Namespace == dnsNamespace && proto == corev1.ProtocolUDP {
		// O DNS do cluster passa para TCP, na mesma porta, quando a resposta não cabe em UDP. Isso é
		// raro demais para depender de a coleta ter visto.
		tcp := corev1.ProtocolTCP
		ports = append(ports, networkingv1.NetworkPolicyPort{Protocol: &tcp, Port: &port})
	}
	if r.Direction == Ingress {
		for i := range t.Spec.Ingress {
			if same(t.Spec.Ingress[i].From, peers) {
				t.Spec.Ingress[i].Ports = addPorts(t.Spec.Ingress[i].Ports, ports)
				return nil
			}
		}
		t.Spec.Ingress = append(t.Spec.Ingress, networkingv1.NetworkPolicyIngressRule{From: peers, Ports: ports})
		return nil
	}
	for i := range t.Spec.Egress {
		if same(t.Spec.Egress[i].To, peers) {
			t.Spec.Egress[i].Ports = addPorts(t.Spec.Egress[i].Ports, ports)
			return nil
		}
	}
	t.Spec.Egress = append(t.Spec.Egress, networkingv1.NetworkPolicyEgressRule{To: peers, Ports: ports})
	return nil
}

func same(a, b []networkingv1.NetworkPolicyPeer) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func addPorts(list, more []networkingv1.NetworkPolicyPort) []networkingv1.NetworkPolicyPort {
	for _, p := range more {
		if !slices.ContainsFunc(list, func(have networkingv1.NetworkPolicyPort) bool {
			return *have.Port == *p.Port && *have.Protocol == *p.Protocol
		}) {
			list = append(list, p)
		}
	}
	return list
}

// profileName cabe no limite de 63 caracteres sem que dois namespaces longos colidam.
func profileName(ns string) string {
	name := "descoberta-" + ns
	if len(name) <= 63 {
		return name
	}
	return name[:54] + "-" + shortHash(ns)
}

func shortHash(s string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	return fmt.Sprintf("%08x", h.Sum32())
}

func templateName(workload string, used map[string]bool) string {
	base := strings.Trim(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, strings.ToLower(workload)), "-")
	if base == "" {
		base = "workload"
	}
	if len(base) > 54 {
		base = strings.TrimRight(base[:54], "-") + "-" + shortHash(workload)
	}
	name := base
	for i := 2; used[name]; i++ {
		name = fmt.Sprintf("%.58s-%d", base, i)
	}
	used[name] = true
	return name
}
