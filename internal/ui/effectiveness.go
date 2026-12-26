package ui

import (
	"cmp"
	"net/http"
	"slices"
	"sync"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/audit"
	"github.com/luizfao/netpol-operator/internal/effectiveness"
	"github.com/luizfao/netpol-operator/internal/profile"
)

// driftDays é o período em que as alterações desfeitas são contadas.
const driftDays = 30

func (s *Server) effectivenessRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/effectiveness", s.api(s.getEffectiveness))
	mux.Handle("GET /api/effectiveness/{namespace}", s.api(s.getBlocks))
	mux.Handle("PUT /api/effectiveness/{namespace}/monitoring", s.api(s.setMonitoring))
}

// NamespaceEffect é a situação de um namespace no painel.
type NamespaceEffect struct {
	Name   string `json:"name"`
	System bool   `json:"system"`
	effectiveness.Coverage
	Policies int                   `json:"policies"`
	Profiles []string              `json:"profiles,omitempty"`
	Logging  effectiveness.Logging `json:"logging"`
	// Blocked e Allowed são os registros das últimas 24 horas.
	Blocked int `json:"blocked"`
	Allowed int `json:"allowed"`
	// First e Last são o primeiro e o último teste concluído.
	First *TestSummary `json:"first,omitempty"`
	Last  *TestSummary `json:"last,omitempty"`
}

// TestSummary resume um teste com conexões reais.
type TestSummary struct {
	Time time.Time `json:"time"`
	// Checks conta as conexões com resultado; Blocked, as que não passaram.
	Checks  int `json:"checks"`
	Blocked int `json:"blocked"`
	// ShouldBlock e DidBlock comparam o que as policies bloqueiam com o que foi bloqueado.
	ShouldBlock int `json:"shouldBlock"`
	DidBlock    int `json:"didBlock"`
	// ShouldPass e DidPass fazem o mesmo com o que elas liberam.
	ShouldPass int `json:"shouldPass"`
	DidPass    int `json:"didPass"`
}

func summarize(t *v1alpha1.NetworkPolicyTest) *TestSummary {
	out := &TestSummary{Time: t.CreationTimestamp.Time}
	for _, c := range t.Status.Checks {
		if c.Actual == "" || c.Result == v1alpha1.ResultInconclusive {
			continue
		}
		out.Checks++
		blocked := c.Actual == v1alpha1.AccessBlocked
		if blocked {
			out.Blocked++
		}
		switch c.Expected {
		case v1alpha1.AccessBlocked:
			out.ShouldBlock++
			if blocked {
				out.DidBlock++
			}
		case v1alpha1.AccessAllowed:
			out.ShouldPass++
			if !blocked {
				out.DidPass++
			}
		}
	}
	return out
}

// Drift conta as mudanças feitas por fora dos perfis.
type Drift struct {
	Days     int `json:"days"`
	Restored int `json:"restored"`
	Denied   int `json:"denied"`
	// Seconds é o tempo mediano entre a mudança e a correção; nulo quando nenhuma mudança
	// corrigida foi vista pela auditoria no momento em que aconteceu.
	Seconds *float64 `json:"seconds,omitempty"`
}

// driftMaxAge limita a releitura da auditoria: a tela se atualiza a cada poucos segundos, e um mês
// de registros pode ser grande.
const driftMaxAge = time.Minute

type namespaceDrift struct {
	restored, denied int
	delays           []float64
}

type driftCache struct {
	mu sync.Mutex
	at time.Time
	by map[string]*namespaceDrift
}

// drift soma as mudanças dos namespaces que o usuário gerencia.
func (s *Server) drift(allowed map[string]bool, all bool) (*Drift, error) {
	if s.Audit == nil {
		return nil, nil
	}
	by, err := s.driftByNamespace()
	if err != nil {
		return nil, err
	}
	out := &Drift{Days: driftDays}
	var delays []float64
	for ns, d := range by {
		if all || allowed[ns] {
			out.Restored += d.restored
			out.Denied += d.denied
			delays = append(delays, d.delays...)
		}
	}
	if len(delays) > 0 {
		slices.Sort(delays)
		out.Seconds = &delays[len(delays)/2]
	}
	return out, nil
}

// driftByNamespace lê a auditoria no máximo uma vez por driftMaxAge, para todos os usuários. O
// resultado não é alterado depois de guardado.
func (s *Server) driftByNamespace() (map[string]*namespaceDrift, error) {
	s.drifts.mu.Lock()
	defer s.drifts.mu.Unlock()
	if s.drifts.by != nil && time.Since(s.drifts.at) < driftMaxAge {
		return s.drifts.by, nil
	}
	by := map[string]*namespaceDrift{}
	changed := map[audit.Object]time.Time{}
	at := time.Now()
	err := s.Audit.Each(audit.Filter{Since: at.AddDate(0, 0, -driftDays)}, func(e *audit.Event, _ []byte) error {
		if e.Object.Kind != audit.KindPolicy {
			return nil
		}
		d := by[e.Object.Namespace]
		if d == nil {
			d = &namespaceDrift{}
			by[e.Object.Namespace] = d
		}
		switch {
		case e.Result == audit.ResultDenied:
			d.denied++
		case e.Restored:
			d.restored++
			if at, ok := changed[e.Object]; ok {
				d.delays = append(d.delays, e.Time.Sub(at).Seconds())
			}
			delete(changed, e.Object)
		case e.Source == audit.SourceAPI:
			changed[e.Object] = e.Time
		case e.Source == audit.SourceOperator:
			delete(changed, e.Object)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.drifts.at, s.drifts.by = at, by
	return by, nil
}

// getEffectiveness mede só os namespaces que o usuário gerencia: a cobertura e os bloqueios
// mostram onde a rede está aberta e quem tenta passar.
func (s *Server) getEffectiveness(r *http.Request, u *authnv1.UserInfo) (any, error) {
	ctx := r.Context()
	namespaces, all, err := s.managedNamespaces(r, u)
	if err != nil {
		return nil, err
	}
	coverage, err := s.Effect.Measure(ctx)
	if err != nil {
		return nil, err
	}
	var policies networkingv1.NetworkPolicyList
	if err := s.Client.List(ctx, &policies); err != nil {
		return nil, err
	}
	count, managed, profiles := map[string]int{}, map[string]int{}, map[string]map[string]bool{}
	for i := range policies.Items {
		np := &policies.Items[i]
		count[np.Namespace]++
		if np.Labels[profile.LabelManagedBy] == profile.ManagerName {
			if profiles[np.Namespace] == nil {
				profiles[np.Namespace] = map[string]bool{}
			}
			profiles[np.Namespace][np.Labels[profile.LabelProfile]] = true
			managed[np.Namespace]++
		}
	}
	first, last, err := s.testsByNamespace(r)
	if err != nil {
		return nil, err
	}

	out := struct {
		// All diz se o usuário vê o cluster inteiro.
		All        bool                    `json:"all"`
		Persistent bool                    `json:"persistent"`
		Source     effectiveness.Source    `json:"source"`
		Total      effectiveness.Coverage  `json:"total"`
		Baseline   *effectiveness.Baseline `json:"baseline,omitempty"`
		// Managed e Profiles medem o trabalho poupado: policies mantidas e perfis que as definem.
		Managed    int               `json:"managed"`
		Profiles   int               `json:"profiles"`
		Drift      *Drift            `json:"drift,omitempty"`
		Namespaces []NamespaceEffect `json:"namespaces"`
	}{All: all, Persistent: s.Effect.Persistent(), Source: s.Effect.Source(), Namespaces: []NamespaceEffect{}}
	allowed, used := map[string]bool{}, map[string]bool{}
	for i := range namespaces {
		n := &namespaces[i]
		allowed[n.Name] = true
		out.Managed += managed[n.Name]
		view := s.Effect.View(n.Name)
		e := NamespaceEffect{Name: n.Name, System: profile.IsSystem(n.Name, s.OperatorNamespace), Coverage: coverage[n.Name],
			Policies: count[n.Name], Logging: effectiveness.LoggingOf(n.Annotations), Blocked: view.Blocked, Allowed: view.Allowed,
			First: first[n.Name], Last: last[n.Name]}
		for p := range profiles[n.Name] {
			e.Profiles = append(e.Profiles, p)
			used[p] = true
		}
		slices.Sort(e.Profiles)
		if !e.System {
			out.Total.Add(e.Coverage)
		}
		out.Namespaces = append(out.Namespaces, e)
	}
	out.Profiles = len(used)
	if all { // o ponto de partida é do cluster inteiro
		out.Baseline = s.Effect.Baseline()
	}
	out.Drift, err = s.drift(allowed, all)
	return out, err
}

func (s *Server) testsByNamespace(r *http.Request) (first, last map[string]*TestSummary, err error) {
	first, last = map[string]*TestSummary{}, map[string]*TestSummary{}
	if !s.PolicyTests {
		return first, last, nil
	}
	var tests v1alpha1.NetworkPolicyTestList
	if err := s.Client.List(r.Context(), &tests); err != nil {
		return nil, nil, err
	}
	for i := range tests.Items {
		t := &tests.Items[i]
		if t.Status.Phase != v1alpha1.TestCompleted {
			continue
		}
		sum := summarize(t)
		if f := first[t.Namespace]; f == nil || sum.Time.Before(f.Time) {
			first[t.Namespace] = sum
		}
		if l := last[t.Namespace]; l == nil || sum.Time.After(l.Time) {
			last[t.Namespace] = sum
		}
	}
	return first, last, nil
}

func (s *Server) requireManage(r *http.Request, u *authnv1.UserInfo) (string, error) {
	ns := r.PathValue("namespace")
	ok, err := s.managesNetwork(r, u, ns)
	if err == nil && !ok {
		err = &httpError{http.StatusForbidden, "seu usuário não gerencia as NetworkPolicies de " + ns}
	}
	return ns, err
}

// getBlocks devolve o que o OVN registrou de um namespace.
func (s *Server) getBlocks(r *http.Request, u *authnv1.UserInfo) (any, error) {
	name, err := s.requireManage(r, u)
	if err != nil {
		return nil, err
	}
	var ns corev1.Namespace
	if err := s.Client.Get(r.Context(), client.ObjectKey{Name: name}, &ns); err != nil {
		return nil, err
	}
	var policies networkingv1.NetworkPolicyList
	if err := s.Client.List(r.Context(), &policies, client.InNamespace(name)); err != nil {
		return nil, err
	}
	return map[string]any{"name": name, "system": profile.IsSystem(name, s.OperatorNamespace), "policies": len(policies.Items),
		"logging": effectiveness.LoggingOf(ns.Annotations), "source": s.Effect.Source(), "view": s.Effect.View(name)}, nil
}

// setMonitoring é a única escrita da interface em um namespace. Ela só altera a anotação do OVN,
// e a trava netpol-operator-namespace-annotation garante isso também no servidor.
func (s *Server) setMonitoring(r *http.Request, u *authnv1.UserInfo) (any, error) {
	name, err := s.requireManage(r, u)
	if err != nil {
		return nil, err
	}
	var in effectiveness.Logging
	if err := decode(r.Body, &in); err != nil {
		return nil, err
	}
	var ns corev1.Namespace
	if err := s.Client.Get(r.Context(), client.ObjectKey{Name: name}, &ns); err != nil {
		return nil, err
	}
	before := ns.DeepCopy()
	e := audit.Event{Source: audit.SourceUI, Action: "monitoring.stop", Result: audit.ResultSuccess,
		Actor: actor(r, u), Object: audit.Object{Kind: "Namespace", Name: name}}
	old := cmp.Or(before.Annotations[effectiveness.Annotation], "nenhum")
	if in.Enabled {
		if ns.Annotations == nil {
			ns.Annotations = map[string]string{}
		}
		in.Invalid = false
		ns.Annotations[effectiveness.Annotation] = in.Value()
		e.Action = "monitoring.start"
		e.Message = effectiveness.Annotation + ": " + in.Value() + "; valor anterior: " + old
	} else {
		in = effectiveness.Logging{}
		delete(ns.Annotations, effectiveness.Annotation)
		e.Message = effectiveness.Annotation + " retirada; valor anterior: " + old
	}
	err = s.Client.Patch(r.Context(), &ns, client.MergeFrom(before))
	if err != nil {
		e.Result, e.Message = audit.ResultError, err.Error()
	}
	if s.Audit != nil {
		s.Audit.Record(r.Context(), e)
	}
	return in, err
}
