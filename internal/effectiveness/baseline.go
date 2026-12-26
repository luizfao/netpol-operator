package effectiveness

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/luizfao/netpol-operator/internal/profile"
)

const baselineRetry = time.Minute

// Baseline é a primeira medição da cobertura das aplicações, o "antes" da comparação.
type Baseline struct {
	Time time.Time `json:"time"`
	Coverage
}

// Measure calcula a cobertura de cada namespace, inclusive dos que não têm pods.
func (m *Monitor) Measure(ctx context.Context) (map[string]Coverage, error) {
	var namespaces corev1.NamespaceList
	if err := m.Client.List(ctx, &namespaces); err != nil {
		return nil, err
	}
	var list networkingv1.NetworkPolicyList
	if err := m.Client.List(ctx, &list); err != nil {
		return nil, err
	}
	all, _, err := m.inventory().list(ctx, podsMaxAge)
	if err != nil {
		return nil, err
	}
	policies, pods := map[string][]*networkingv1.NetworkPolicy{}, map[string][]pod{}
	for i := range list.Items {
		np := &list.Items[i]
		policies[np.Namespace] = append(policies[np.Namespace], np)
	}
	for _, p := range all {
		pods[p.namespace] = append(pods[p.namespace], p)
	}
	out := make(map[string]Coverage, len(namespaces.Items))
	for i := range namespaces.Items {
		n := namespaces.Items[i].Name
		out[n] = cover(pods[n], policies[n])
	}
	return out, nil
}

// Baseline devolve a primeira medição, ou nil se ainda não houve uma.
func (m *Monitor) Baseline() *Baseline {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.baseline
}

// keepBaseline mede até haver ao menos um pod de aplicação e guarda essa medição.
func (m *Monitor) keepBaseline(ctx context.Context) {
	tick := time.NewTicker(baselineRetry)
	defer tick.Stop()
	for m.Baseline() == nil {
		if err := m.measureBaseline(ctx); err != nil && ctx.Err() == nil {
			logf.FromContext(ctx).WithName("effectiveness").Error(err, "falha ao medir a cobertura inicial")
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (m *Monitor) measureBaseline(ctx context.Context) error {
	by, err := m.Measure(ctx)
	if err != nil {
		return err
	}
	b := &Baseline{Time: m.clock().UTC()}
	for ns, c := range by {
		if !profile.IsSystem(ns, m.OperatorNamespace) {
			b.Add(c)
		}
	}
	if b.Pods == 0 {
		return nil
	}
	if err := m.saveBaseline(b); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.baseline = b
	return nil
}

// Persistent diz se a primeira medição sobrevive a um reinício.
func (m *Monitor) Persistent() bool { return m.Dir != "" }

func (m *Monitor) baselineFile() string { return filepath.Join(m.Dir, "baseline.json") }

func (m *Monitor) saveBaseline(b *Baseline) error {
	if m.Dir == "" {
		return nil
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(m.Dir, ".tmp-") // criado com permissão 0600
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(raw)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), m.baselineFile())
}

// Load lê a primeira medição. Um arquivo ilegível muda de nome, para não impedir o operador de
// subir nem se perder.
func (m *Monitor) Load(ctx context.Context) error {
	if m.Dir == "" {
		return nil
	}
	if err := os.MkdirAll(m.Dir, 0o700); err != nil {
		return err
	}
	raw, err := os.ReadFile(m.baselineFile())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	b := &Baseline{}
	if err := json.Unmarshal(raw, b); err != nil {
		logf.FromContext(ctx).WithName("effectiveness").Error(err, "medição inicial ilegível, será feita outra")
		return os.Rename(m.baselineFile(), m.baselineFile()+".invalido")
	}
	m.baseline = b
	return nil
}
