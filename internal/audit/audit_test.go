package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	admissionapi "k8s.io/api/admission/v1"
	authnv1 "k8s.io/api/authentication/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

var ctx = context.Background()

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir, nil, 0)
	must(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func query(t *testing.T, s *Store, f Filter) []Event {
	t.Helper()
	list, err := s.Query(f, 100)
	must(t, err)
	return list
}

func policy(name string, labels map[string]string) *networkingv1.NetworkPolicy {
	return &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: name, Labels: labels}}
}

func event(user, name string) Event {
	e := Change(SourceAPI, nil, policy(name, nil))
	e.Actor.User = user
	return e
}

func dataFile(t *testing.T, dir string) string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "audit-*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("arquivos: %v", files)
	}
	return files[0]
}

func TestStoreSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	s.Record(ctx, event("ana", "a"))
	s.Record(ctx, event("bia", "b"))
	if _, err := Open(dir, nil, 0); err == nil {
		t.Fatal("dois processos no mesmo diretório")
	}
	must(t, s.Close())

	s = open(t, dir)
	if st := s.Status(); st.Integrity != "" || !st.Persistent {
		t.Fatalf("%+v", st)
	}
	list := query(t, s, Filter{})
	if len(list) != 4 || list[0].Seq != 4 || list[1].Actor.User != "bia" || list[3].Action != "audit.start" {
		t.Fatalf("%+v", list)
	}
	if l := query(t, s, Filter{User: "ANA", Namespace: "loja", Action: ActionCreate}); len(l) != 1 || l[0].Object.Name != "a" {
		t.Fatalf("filtro: %+v", l)
	}
	if l := query(t, s, Filter{Before: 3}); len(l) != 2 || l[0].Seq != 2 {
		t.Fatalf("página: %+v", l)
	}
	if l := query(t, s, Filter{Since: time.Now().Add(time.Hour)}); len(l) != 0 {
		t.Fatalf("data: %+v", l)
	}
}

func TestStoreDetectsTampering(t *testing.T) {
	for name, tamper := range map[string]func([]string) []string{
		"editar":  func(l []string) []string { l[2] = strings.Replace(l[2], "bia", "ana", 1); return l },
		"retirar": func(l []string) []string { return append(l[:2], l[3:]...) },
		"trocar":  func(l []string) []string { l[1], l[2] = l[2], l[1]; return l },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := open(t, dir)
			for _, u := range []string{"ana", "bia", "caio"} {
				s.Record(ctx, event(u, u))
			}
			must(t, s.Close())
			raw, err := os.ReadFile(dataFile(t, dir))
			must(t, err)
			must(t, os.WriteFile(dataFile(t, dir), []byte(strings.Join(tamper(strings.SplitAfter(string(raw), "\n")), "")), 0o600))
			if st := open(t, dir).Status(); st.Integrity == "" {
				t.Fatal("alteração não detectada")
			}
		})
	}
}

func TestStoreRecoversFromCutLine(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	s.Record(ctx, event("ana", "a"))
	must(t, s.Close())
	f, err := os.OpenFile(dataFile(t, dir), os.O_APPEND|os.O_WRONLY, 0o600)
	must(t, err)
	_, _ = f.WriteString(`{"hash":"abc`)
	must(t, f.Close())
	s = open(t, dir)
	if st := s.Status(); st.Integrity != "" {
		t.Fatal(st.Integrity)
	}
	if l := query(t, s, Filter{}); len(l) != 3 || l[0].Seq != 3 {
		t.Fatalf("%+v", l)
	}
}

func TestStoreKeepsEventsWhileVolumeFails(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	s.dir = filepath.Join(dir, "sumiu")
	s.Record(ctx, event("ana", "a"))
	if s.Status().WriteError == "" {
		t.Fatal("a falha não aparece")
	}
	s.dir = dir
	must(t, s.maintain(ctx))
	if s.Status().WriteError != "" || len(query(t, s, Filter{User: "ana"})) != 1 {
		t.Fatal("o evento não foi gravado depois")
	}
	must(t, s.Close())
	if st := open(t, dir).Status(); st.Integrity != "" {
		t.Fatal(st.Integrity)
	}
}

func TestRetention(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	s.retention = 48 * time.Hour
	s.Record(ctx, event("ana", "antigo"))
	s.now = func() time.Time { return time.Now().Add(96 * time.Hour) }
	s.Record(ctx, event("ana", "novo"))
	must(t, s.maintain(ctx))
	l := query(t, s, Filter{})
	if len(l) != 2 || l[0].Action != "audit.prune" || l[1].Object.Name != "novo" {
		t.Fatalf("%+v", l)
	}
	must(t, s.Close())
	if st := open(t, dir).Status(); st.Integrity != "" {
		t.Fatalf("apagar pela retenção não é adulteração: %s", st.Integrity)
	}
}

func TestMemoryIsBounded(t *testing.T) {
	var out bytes.Buffer
	s, err := Open("", &out, 0)
	must(t, err)
	e := event("ana", "a")
	e.Message = strings.Repeat("x", 1<<20)
	for range 40 {
		s.Record(ctx, e)
	}
	if s.buffer.size > maxBuffer || len(query(t, s, Filter{})) < 20 {
		t.Fatalf("%d bytes", s.buffer.size)
	}
	if strings.Count(out.String(), "\n") != 41 {
		t.Fatal("a saída padrão deve receber tudo")
	}
}

func TestWebhook(t *testing.T) {
	s := open(t, "")
	h := &Webhook{Recorder: s, Self: "operador"}
	send := func(user, kind string, op admissionapi.Operation, before, after any, dry bool) {
		raw := func(v any) runtime.RawExtension {
			if v == nil {
				return runtime.RawExtension{}
			}
			b, err := json.Marshal(v)
			must(t, err)
			return runtime.RawExtension{Raw: b}
		}
		if !h.Handle(ctx, admission.Request{AdmissionRequest: admissionapi.AdmissionRequest{
			Kind: metav1.GroupVersionKind{Kind: kind}, Operation: op, DryRun: &dry,
			UserInfo: authnv1.UserInfo{Username: user, Groups: []string{"time"}}, OldObject: raw(before), Object: raw(after),
		}}).Allowed {
			t.Fatal("o webhook nunca recusa")
		}
	}
	a, b := policy("p", nil), policy("p", map[string]string{"x": "y"})
	noted := policy("p", nil)
	noted.Annotations = map[string]string{"nota": "1"}
	send("ana", KindPolicy, admissionapi.Create, nil, a, true)
	send("operador", KindPolicy, admissionapi.Create, nil, a, false)
	send("ana", KindPolicy, admissionapi.Update, a, noted, false)
	send("ana", "Pod", admissionapi.Create, nil, a, false)
	if l := query(t, s, Filter{Source: SourceAPI}); len(l) != 0 {
		t.Fatalf("não deveria registrar: %+v", l)
	}
	send("ana", KindPolicy, admissionapi.Update, a, b, false)
	send("bia", KindPolicy, admissionapi.Delete, b, nil, false)
	send("ana", KindClusterRoleBinding, admissionapi.Create, nil, &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "g"}, RoleRef: rbacv1.RoleRef{Name: "netpol-operator-admin"},
		Subjects: []rbacv1.Subject{{Kind: "User", Name: "caio"}}}, false)
	l := query(t, s, Filter{Source: SourceAPI})
	if len(l) != 3 || l[2].Action != ActionUpdate || l[2].Before == nil || l[2].Actor.Groups[0] != "time" ||
		l[1].Action != ActionDelete || l[1].Actor.User != "bia" || !strings.Contains(string(l[0].After), "caio") {
		t.Fatalf("%+v", l)
	}
}

// Com o cache atrasado, o que o webhook já registrou não pode virar uma exclusão que não houve.
func TestWatcherChecksStaleCache(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1alpha1.AddToScheme(scheme)
	np := policy("nova", nil)
	stale := fake.NewClientBuilder().WithScheme(scheme).Build()
	live := fake.NewClientBuilder().WithScheme(scheme).WithObjects(np).Build()
	s := open(t, t.TempDir())
	w := &Watcher{Store: s, Client: stale, Live: live}
	must(t, w.sweep(ctx))
	s.Record(ctx, Change(SourceAPI, nil, np))
	for range 3 {
		must(t, w.sweep(ctx))
	}
	if l := query(t, s, Filter{Source: SourceObserved}); len(l) != 0 {
		t.Fatalf("exclusão que não houve: %+v", l)
	}
	must(t, live.Delete(ctx, np))
	must(t, w.sweep(ctx))
	if l := query(t, s, Filter{Source: SourceObserved}); len(l) != 1 || l[0].Action != ActionDelete {
		t.Fatalf("a exclusão real se perdeu: %+v", l)
	}
}

func TestWatcherFindsUnrecordedChanges(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1alpha1.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(policy("antiga", nil), policy("outra", nil)).Build()
	dir := t.TempDir()
	s := open(t, dir)
	w := &Watcher{Store: s, Client: c, Live: c}
	step := func() []Event {
		t.Helper()
		must(t, w.sweep(ctx))
		must(t, w.sweep(ctx))
		return query(t, s, Filter{Source: SourceObserved})
	}
	if l := step(); len(l) != 0 {
		t.Fatalf("o que já existia não é novidade: %+v", l)
	}

	// Uma alteração registrada não aparece de novo.
	np := policy("nova", nil)
	must(t, c.Create(ctx, np))
	s.Record(ctx, Change(SourceAPI, nil, np))
	if l := step(); len(l) != 0 {
		t.Fatalf("%+v", l)
	}

	// Um pedido registrado que não aconteceu é desmentido.
	s.Record(ctx, Change(SourceAPI, np, nil))
	if l := step(); len(l) != 1 || l[0].Action != ActionCreate || l[0].Object.Name != "nova" {
		t.Fatalf("%+v", l)
	}

	// O que mudou com o operador parado aparece na volta.
	must(t, s.maintain(ctx))
	must(t, s.Close())
	must(t, c.Delete(ctx, policy("antiga", nil)))
	got := policy("", nil)
	must(t, c.Get(ctx, client.ObjectKey{Namespace: "loja", Name: "outra"}, got))
	got.Spec.PolicyTypes = []networkingv1.PolicyType{"Egress"}
	must(t, c.Update(ctx, got))
	s = open(t, dir)
	w = &Watcher{Store: s, Client: c, Live: c}
	found := map[string]string{}
	for _, e := range step()[:2] {
		found[e.Object.Name] = e.Action
	}
	if found["antiga"] != ActionDelete || found["outra"] != ActionUpdate {
		t.Fatalf("%v", found)
	}
	if l := step(); len(l) != 3 {
		t.Fatalf("cada diferença aparece uma vez: %+v", l)
	}
}

// O que vem do pedido tem tamanho limitado, em qualquer campo.
func TestLongFields(t *testing.T) {
	s, err := Open("", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", 100_000)
	s.Record(context.Background(), Event{Message: long, Object: Object{Kind: KindTest, Namespace: long, Name: long}})
	l, err := s.Query(Filter{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if o := l[0].Object; len(o.Namespace) > 300 || len(o.Name) > 300 || len(l[0].Message) > 3000 {
		t.Errorf("namespace %d, nome %d, mensagem %d", len(o.Namespace), len(o.Name), len(l[0].Message))
	}
}
