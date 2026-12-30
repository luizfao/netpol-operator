package discovery

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/yaml"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/cluster"
	"github.com/luizfao/netpol-operator/internal/profile"
)

type dns map[string]string

func (d dns) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if ip, ok := d[host]; ok {
		return []netip.Addr{netip.MustParseAddr(ip)}, nil
	}
	return nil, &net.DNSError{IsNotFound: true}
}

var facts = &cluster.Facts{
	OpenShift: true, PodNetworks: []string{"10.128.0.0/14"}, ServiceNetworks: []string{"172.30.0.0/16"},
	Nodes:        []cluster.Node{{Name: "n1", IPs: []string{"192.0.2.10"}}},
	APIEndpoints: []string{"192.0.2.10"}, APIPort: 6443, IngressVIPs: []string{"192.0.2.3"},
}

func pod(ns, name string, labels map[string]string) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: labels}}
}

func manager(t *testing.T) (*Manager, *time.Time) {
	t.Helper()
	p, udp := int32(8443), corev1.ProtocolTCP
	name := "https"
	c := fake.NewClientBuilder().WithObjects(
		pod("loja", "web-1", map[string]string{"app": "web", "pod-template-hash": "abc", "version": "3"}),
		pod("loja", "lote-1", nil),
		pod("banco", "pg-0", map[string]string{"app": "pg", "role": "db", "statefulset.kubernetes.io/pod-name": "pg-0"}),
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "banco", Name: "pg"}, Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": "pg"},
			Ports:    []corev1.ServicePort{{Name: name, Port: 443, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromString("tls")}}}},
		&discoveryv1.EndpointSlice{
			ObjectMeta: metav1.ObjectMeta{Namespace: "banco", Name: "pg-x", Labels: map[string]string{discoveryv1.LabelServiceName: "pg"}},
			Endpoints:  []discoveryv1.Endpoint{{Addresses: []string{"10.128.0.9"}, TargetRef: &corev1.ObjectReference{Kind: "Pod"}}},
			Ports:      []discoveryv1.EndpointPort{{Name: &name, Port: &p, Protocol: &udp}}},
	).Build()
	now := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	m := &Manager{Pods: c, Reader: c, Resolver: dns{"api.parceiro.example.": "203.0.113.5"},
		Discover: func(context.Context) (*cluster.Facts, error) { return facts, nil }, now: func() time.Time { return now }}
	return m, &now
}

func end(ip string, port int32, kind, ns, name, owner string) Endpoint {
	e := Endpoint{IP: netip.MustParseAddr(ip), Port: port, Kind: kind, Namespace: ns, Name: name}
	if owner != "" {
		e.OwnerKind, e.OwnerName = "Deployment", owner
	}
	return e
}

func web(port int32) Endpoint { return end("10.128.0.5", port, "Pod", "loja", "web-1", "web") }

// both gera a ida, com SYN, e a volta, com SYN_ACK.
func both(cl, srv Endpoint) []Flow {
	return []Flow{{Src: cl, Dst: srv, Protocol: corev1.ProtocolTCP, Syn: true},
		{Src: srv, Dst: cl, Protocol: corev1.ProtocolTCP, SynAck: true}}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func rows(t *testing.T, m *Manager) map[string]Row {
	t.Helper()
	c, _, err := m.Snapshot("loja", -1)
	must(t, err)
	out := map[string]Row{}
	for _, r := range c.View(facts).Rows {
		out[string(r.Direction)+" "+r.Peer.Name] = r
	}
	return out
}

// Um cenário inteiro: coleta, enriquecimento, tela e policies.
func TestCollectAndExport(t *testing.T) {
	m, _ := manager(t)
	ctx := context.Background()
	must(t, m.refreshFacts(ctx))
	must(t, m.Begin("loja", "ana", time.Hour, false))
	pg := end("10.128.0.9", 8443, "Pod", "banco", "pg-0", "pg")
	var in []Flow
	in = append(in, both(web(40000), end("172.30.1.1", 443, "Service", "banco", "pg", ""))...)
	in = append(in, both(web(40000), pg)...)
	in = append(in, both(web(40001), end("203.0.113.5", 443, "", "", "", ""))...)
	in = append(in, both(web(40002), end("172.30.0.1", 443, "Service", "default", "kubernetes", ""))...)
	in = append(in, both(web(40003), end("192.0.2.3", 443, "", "", "", ""))...)
	in = append(in, both(end("10.128.0.2", 50000, "Node", "", "n1", ""), web(8080))...)
	in = append(in,
		Flow{Src: web(40004), Dst: end("198.51.100.7", 22, "", "", "", ""), Protocol: corev1.ProtocolTCP, Syn: true},
		Flow{Src: end("169.254.169.254", 80, "", "", "", ""), Dst: web(40007), Protocol: corev1.ProtocolTCP, SynAck: true},
		Flow{Src: web(40005), Dst: end("10.129.9.9", 9000, "", "", "", ""), Protocol: corev1.ProtocolTCP, SynAck: false, Syn: true},
		Flow{Src: end("172.30.0.10", 53, "Service", "openshift-dns", "dns-default", ""), Dst: web(40006),
			Protocol: corev1.ProtocolUDP, DNSName: "API.parceiro.example"},
		Flow{Src: end("172.30.0.10", 53, "Service", "openshift-dns", "dns-default", ""), Dst: web(40006),
			Protocol: corev1.ProtocolUDP, DNSName: "outro.example"},
	)
	m.Ingest(in)
	must(t, m.lookupTargets(ctx))
	must(t, m.resolveNames(ctx))

	got := rows(t, m)
	for key, want := range map[string]struct {
		class     Class
		suggested bool
	}{
		"egress pg":               {ClassPod, true},
		"egress 203.0.113.5":      {ClassExternal, true},
		"egress kubernetes":       {ClassAPI, true},
		"egress 192.0.2.3":        {ClassRoutes, true},
		"ingress nós do cluster":  {ClassNode, true},
		"egress 198.51.100.7":     {ClassExternal, false}, // sem resposta
		"egress 169.254.169.254":  {ClassExternal, false}, // metadados da nuvem, mesmo com resposta
		"egress 10.129.9.9":       {ClassUnknown, false},  // pod que ninguém identificou
		"egress dns-default":      {ClassPod, false},      // o Service não existe neste cenário
		"egress nada além destes": {},
	} {
		if r := got[key]; r.Class != want.class || r.Suggested != want.suggested {
			t.Errorf("%s: %q sugerida=%v (%s)", key, r.Class, r.Suggested, r.Problem)
		}
	}
	if len(got) != 9 {
		t.Errorf("linhas: %d", len(got))
	}
	// A chamada pelo Service e a chegada no pod são a mesma conexão.
	if r := got["egress pg"]; r.Peer.Kind != "Deployment" || r.Service != "pg" || r.Port != 8443 {
		t.Errorf("Service e pod não foram unidos: %+v", r)
	}
	if r := got["egress 203.0.113.5"]; len(r.Names) != 1 || r.Names[0] != "api.parceiro.example" {
		t.Errorf("nome: %v", r.Names)
	}

	var ids []string
	for _, r := range got {
		if r.Suggested {
			ids = append(ids, r.ID)
		}
	}
	c, _, _ := m.Snapshot("loja", -1)
	if v := c.View(facts); len(v.UnmatchedNames) != 1 || v.UnmatchedNames[0] != "outro.example" {
		t.Errorf("nomes sem IP: %v", v.UnmatchedNames)
	}
	p, notes, err := c.Profile(facts, ids)
	must(t, err)
	if len(notes) != 2 || !strings.Contains(notes[0], "DNS do cluster") || !strings.Contains(notes[1], "api.parceiro.example") {
		t.Errorf("avisos: %v", notes)
	}
	doc, _ := yaml.Marshal(p.Spec)
	want := `description: Gerado da descoberta de tráfego do namespace loja
mode: DryRun
namespaces:
- loja
policies:
- name: bloqueio
  spec:
    podSelector: {}
    policyTypes:
    - Ingress
    - Egress
- clusterEgress:
  - type: APIServer
  - type: Routes
  name: web
  spec:
    egress:
    - ports:
      - port: 443
        protocol: TCP
      to:
      - ipBlock:
          cidr: 203.0.113.5/32
    - ports:
      - port: 8443
        protocol: TCP
      to:
      - namespaceSelector:
          matchLabels:
            kubernetes.io/metadata.name: banco
        podSelector:
          matchLabels:
            app: pg
            role: db
    - ports: # acrescentada: a coleta só viu a resposta do Service do DNS
      - port: 5353
        protocol: UDP
      - port: 5353
        protocol: TCP
      to:
      - namespaceSelector:
          matchLabels:
            kubernetes.io/metadata.name: openshift-dns
        podSelector:
          matchLabels:
            dns.operator.openshift.io/daemonset-dns: default
    ingress:
    - from:
      - namespaceSelector:
          matchLabels:
            policy-group.network.openshift.io/host-network: ""
      ports:
      - port: 8080
        protocol: TCP
    podSelector:
      matchLabels:
        app: web
    policyTypes:
    - Ingress
    - Egress
`
	norm := func(s string) string { // a ordem das regras não importa
		var x v1alpha1.NetworkPolicyProfileSpec
		must(t, yaml.Unmarshal([]byte(s), &x))
		if e := x.Policies[1].Spec.Egress; e[0].To[0].IPBlock == nil {
			e[0], e[1] = e[1], e[0]
		}
		if e := x.Policies[1].ClusterEgress; e[0].Type != v1alpha1.EgressAPIServer {
			e[0], e[1] = e[1], e[0]
		}
		out, _ := yaml.Marshal(x)
		return string(out)
	}
	if norm(string(doc)) != norm(want) {
		t.Errorf("perfil:\n%s", doc)
	}
	if _, err := profile.Render(p, facts); err != nil {
		t.Error(err)
	}
	// Uma conexão que não pode virar regra é recusada, e não ignorada.
	if _, _, err := c.Profile(facts, []string{got["egress 10.129.9.9"].ID}); !errors.Is(err, ErrInvalid) {
		t.Errorf("IP interno desconhecido: %v", err)
	}
	if p, _, err := c.Profile(facts, nil); err != nil || len(p.Spec.Policies) != 1 {
		t.Errorf("sem conexões, só o bloqueio: %v", err)
	}
}

func TestOrient(t *testing.T) {
	a, b := web(45000), web(8080)
	for name, tc := range map[string]struct {
		f     Flow
		reply bool
	}{
		"syn":            {Flow{Src: a, Dst: b, Syn: true}, false},
		"syn-ack":        {Flow{Src: b, Dst: a, SynAck: true}, true},
		"meio, ida":      {Flow{Src: a, Dst: b}, false},
		"meio, volta":    {Flow{Src: b, Dst: a}, true},
		"porta alta syn": {Flow{Src: web(1000), Dst: web(45000), Syn: true}, false},
	} {
		cl, srv, reply, sure := tc.f.orient(func(*Endpoint) bool { return false })
		if !sure {
			t.Errorf("%s: o sentido deveria ser certo", name)
		}
		if reply != tc.reply {
			t.Errorf("%s: resposta=%v", name, reply)
		}
		if name == "porta alta syn" {
			if srv.Port != 45000 {
				t.Errorf("%s: o SYN deve valer mais que a porta", name)
			}
		} else if cl.Port != 45000 || srv.Port != 8080 {
			t.Errorf("%s: cliente %d, servidor %d", name, cl.Port, srv.Port)
		}
	}
}

func TestLifecycleAndLimits(t *testing.T) {
	m, now := manager(t)
	m.Dir = t.TempDir()
	must(t, m.Load(context.Background()))
	for _, bad := range []error{m.Begin("../x", "ana", time.Hour, false), m.Begin("loja", "ana", time.Second, false),
		m.Begin("loja", "ana", MaxDuration+1, false)} {
		if !errors.Is(bad, ErrInvalid) {
			t.Errorf("pedido aceito: %v", bad)
		}
	}
	flow := both(web(40000), end("203.0.113.5", 443, "", "", "", ""))
	m.Ingest(flow)
	if len(m.List()) != 0 {
		t.Error("guardou tráfego sem coleta ligada")
	}
	must(t, m.Begin("loja", "ana", time.Hour, false))
	m.Ingest(flow)
	_, rev, err := m.Snapshot("loja", 0)
	must(t, err)
	if c, _, _ := m.Snapshot("loja", rev); c != nil {
		t.Error("sem mudança, não há o que enviar")
	}

	// O prazo encerra a coleta mesmo antes da varredura periódica.
	*now = now.Add(2 * time.Hour)
	m.Ingest(both(web(40000), end("203.0.113.6", 443, "", "", "", "")))
	must(t, m.expireAndSave())
	if l := m.List(); l[0].Active || l[0].Connections != 1 {
		t.Errorf("coleta vencida: %+v", l[0])
	}

	// Outro processo continua de onde este parou.
	next, _ := manager(t)
	next.Dir = m.Dir
	must(t, os.WriteFile(filepath.Join(m.Dir, "quebrado.json"), []byte("{"), 0o600))
	must(t, next.Load(context.Background()))
	if l := next.List(); len(l) != 1 || l[0].Connections != 1 {
		t.Fatalf("carregado: %+v", l)
	}
	if st, err := os.Stat(filepath.Join(m.Dir, "loja.json")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("arquivo: %v %v", st, err)
	}
	must(t, next.Begin("loja", "ana", time.Hour, false))
	if next.List()[0].Connections != 1 {
		t.Error("continuar perdeu os dados")
	}
	must(t, next.Begin("loja", "ana", time.Hour, true))
	if next.List()[0].Connections != 0 {
		t.Error("recomeçar manteve os dados")
	}

	// Uma varredura não cresce sem limite.
	for port := int32(1); port <= maxConnections+50; port++ {
		next.Ingest([]Flow{{Src: web(40000), Dst: end("203.0.113.5", port, "", "", "", ""), Protocol: corev1.ProtocolTCP, Syn: true}})
	}
	if l := next.List()[0]; l.Connections != maxConnections || !l.Truncated {
		t.Errorf("limite: %+v", l)
	}
	must(t, next.Delete("loja"))
	if _, err := os.Stat(filepath.Join(m.Dir, "loja.json")); !os.IsNotExist(err) {
		t.Error("o arquivo continuou no disco")
	}
	if err := next.Stop("loja"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

func str(s string) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: s}}
}
func num(n int64) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: n}}
}

func TestReceiver(t *testing.T) {
	token := strings.Repeat("t", minToken)
	file := filepath.Join(t.TempDir(), "token")
	must(t, os.WriteFile(file, []byte(token+"\n"), 0o600))
	var got []Flow
	r := &Receiver{TokenFile: file, Ingest: func(f []Flow) { got = append(got, f...) }}
	srv := httptest.NewServer(r.Handler())
	defer srv.Close()

	record := func(attrs map[string]*commonpb.AnyValue) *logspb.LogRecord {
		rec := &logspb.LogRecord{}
		for k, v := range attrs {
			rec.Attributes = append(rec.Attributes, &commonpb.KeyValue{Key: k, Value: v})
		}
		return rec
	}
	attrs := map[string]*commonpb.AnyValue{
		"protocol": num(6), "source.address": str("10.128.0.5"), "source.port": num(40000), "source.k8s.kind": str("Pod"),
		"source.k8s.namespace.name": str("loja"), "source.k8s.name": str("web-1"), "source.k8s.owner.name": str("web"),
		"source.k8s.owner.kind": str("Deployment"), "destination.address": str("203.0.113.5"), "destination.port": num(443),
		"tcp.flags": {Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: []*commonpb.AnyValue{str("SYN"), str("ACK")}}}},
	}
	icmp := map[string]*commonpb.AnyValue{"protocol": num(1), "source.address": str("10.0.0.1"), "destination.address": str("10.0.0.2")}
	bad := map[string]*commonpb.AnyValue{"protocol": num(6), "source.address": str("x"), "destination.address": str("10.0.0.2")}
	body, _ := proto.Marshal(&logspb.LogsData{ResourceLogs: []*logspb.ResourceLogs{{ScopeLogs: []*logspb.ScopeLogs{{
		LogRecords: []*logspb.LogRecord{record(attrs), record(icmp), record(bad)}}}}}})
	post := func(auth, typ string, b []byte) int {
		req, _ := http.NewRequest("POST", srv.URL+"/v1/logs", bytes.NewReader(b))
		req.Header.Set("Authorization", auth)
		req.Header.Set("Content-Type", typ)
		res, err := http.DefaultClient.Do(req)
		must(t, err)
		_ = res.Body.Close()
		return res.StatusCode
	}
	const pb = "application/x-protobuf"
	for _, auth := range []string{"", token, "Bearer ", "Bearer errado"} {
		if code := post(auth, pb, body); code != 401 {
			t.Errorf("token %q: %d", auth, code)
		}
	}
	if code := post("Bearer "+token, "application/json", body); code != 415 {
		t.Errorf("json: %d", code)
	}
	if code := post("Bearer "+token, pb, []byte("lixo")); code != 400 {
		t.Errorf("lixo: %d", code)
	}
	if code := post("Bearer "+token, pb, make([]byte, maxOTLPBody+1)); code != 413 {
		t.Errorf("grande demais: %d", code)
	}
	if len(got) != 0 {
		t.Fatal("aceitou dados de um pedido recusado")
	}
	if code := post("Bearer "+token, pb, body); code != 200 || len(got) != 1 {
		t.Fatalf("%d, %d fluxos", code, len(got))
	}
	if f := got[0]; !f.Syn || f.SynAck || f.Src.OwnerName != "web" || f.Dst.Port != 443 || f.Protocol != corev1.ProtocolTCP {
		t.Errorf("%+v", f)
	}
	must(t, os.WriteFile(file, []byte("curto"), 0o600))
	if code := post("Bearer curto", pb, body); code != 503 {
		t.Errorf("token fraco: %d", code)
	}
}

func TestUsableName(t *testing.T) {
	for in, want := range map[string]bool{"api.example.com.": true, "pg.banco.svc.cluster.local": false, "localhost": false,
		"<img src=x>.com": false, "cloudresourcemanager": true, "kubernetes.default.svc.cluster": false, "a..b": false, "5.2.0.192.in-addr.arpa": false, "_sip._tcp.example.com": true} {
		if _, ok := usableName(in); ok != want {
			t.Errorf("%s: %v", in, ok)
		}
	}
}

// Achados do teste em OpenShift real, na 0.4.0.
func TestRealClusterFindings(t *testing.T) {
	m, _ := manager(t)
	ctx := context.Background()
	lab := *facts
	lab.AppsDomain = "apps.lab.example"
	must(t, m.Begin("loja", "ana", time.Hour, false))
	dnsPod := end("10.128.0.53", 5353, "Pod", "openshift-dns", "dns-1", "dns-default")
	m.Pods = fake.NewClientBuilder().WithObjects(pod("loja", "web-1", map[string]string{"app": "web"}),
		pod("openshift-dns", "dns-1", map[string]string{"dns": "default", "rht.comp_ver": "8.6.3", "rht.prod_ver": "2026-Q3"})).Build()
	in := append(both(web(40001), end("203.0.113.9", 443, "", "", "", "")),
		Flow{Src: web(40002), Dst: dnsPod, Protocol: corev1.ProtocolUDP})
	for _, n := range []string{"cloudresourcemanager", "kubernetes.default.svc.cluster", "loja.apps", "web.apps.lab"} {
		in = append(in, Flow{Src: dnsPod, Dst: web(40002), Protocol: corev1.ProtocolUDP, DNSName: n})
	}
	m.Ingest(in)
	must(t, m.lookupTargets(ctx))
	c, _, _ := m.Snapshot("loja", -1)
	v := c.View(&lab)
	if len(v.UnmatchedNames) != 1 || v.UnmatchedNames[0] != "cloudresourcemanager" {
		t.Errorf("nomes sem IP: %v", v.UnmatchedNames)
	}
	var ids []string
	for _, r := range v.Rows {
		ids = append(ids, r.ID)
	}
	p, notes, err := c.Profile(&lab, ids)
	must(t, err)
	if len(notes) != 1 || !strings.Contains(notes[0], "203.0.113.9") {
		t.Errorf("falta o aviso do IP sem nome: %v", notes)
	}
	doc, _ := yaml.Marshal(p.Spec.Policies[1])
	if strings.Contains(string(doc), "rht.") {
		t.Errorf("label com versão no seletor:\n%s", doc)
	}
	for _, e := range p.Spec.Policies[1].Spec.Egress {
		if e.To[0].PodSelector != nil && (len(e.Ports) != 2 || *e.Ports[1].Protocol != corev1.ProtocolTCP || e.Ports[1].Port.IntValue() != 5353) {
			t.Errorf("DNS sem TCP:\n%s", doc)
		}
	}
}
