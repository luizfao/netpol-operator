package effectiveness

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

// O monitor de ponta a ponta: lê os nós, mostra o bloqueio, mede a cobertura e para com o contexto.
func TestStart(t *testing.T) {
	at := time.Now().UTC().Add(-time.Minute)
	m := newMonitor(fakeLogs{"n1": line(at, at, "NP:loja:Ingress", "drop", "10.0.0.9", "10.0.0.1")},
		namespace("loja", `{"deny":"alert"}`), runningPod("loja", "web", "10.0.0.1", nil, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- m.Start(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for m.View("loja").Blocked != 1 || m.Baseline() == nil || !m.Source().Active {
		if time.Now().After(deadline) {
			t.Fatalf("não leu o log: %+v %+v %+v", m.View("loja"), m.Baseline(), m.Source())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if s := m.Source(); s.Nodes != 1 || s.Error != "" {
		t.Errorf("fonte: %+v", s)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("não parou com o contexto")
	}
}

func TestOVNLogsNodes(t *testing.T) {
	pod := func(ns, name, app string, containers ...string) *corev1.Pod {
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: map[string]string{"app": app}}}
		for _, c := range containers {
			p.Spec.Containers = append(p.Spec.Containers, corev1.Container{Name: c})
		}
		return p
	}
	logs := OVNLogs{Client: kubefake.NewClientset(
		pod(ovnNamespace, "nó", "ovnkube-node", "ovn-controller", ovnContainer),
		pod(ovnNamespace, "sem-o-log", "ovnkube-node", "ovn-controller"),
		pod(ovnNamespace, "outro", "ovnkube-control-plane", ovnContainer),
		pod("loja", "imitacao", "ovnkube-node", ovnContainer))}
	if got, err := logs.Nodes(context.Background()); err != nil || !slices.Equal(got, []string{"nó"}) {
		t.Errorf("nós: %v %v", got, err)
	}
	r, err := logs.Follow(context.Background(), "nó", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
}

// Uma medição ilegível é guardada com outro nome, e o operador sobe assim mesmo.
func TestLoadInvalidBaseline(t *testing.T) {
	m := newMonitor(nil)
	if err := m.Load(context.Background()); err != nil || m.Persistent() {
		t.Fatalf("sem volume: %v", err)
	}
	m.Dir = t.TempDir()
	if err := m.Load(context.Background()); err != nil || !m.Persistent() {
		t.Fatalf("volume vazio: %v", err)
	}
	if err := os.WriteFile(m.baselineFile(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Load(context.Background()); err != nil || m.Baseline() != nil {
		t.Fatalf("medição ilegível: %+v %v", m.Baseline(), err)
	}
	if _, err := os.Stat(m.baselineFile() + ".invalido"); err != nil {
		t.Error(err)
	}
}
