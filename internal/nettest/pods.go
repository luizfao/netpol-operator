package nettest

import (
	"maps"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

const (
	// LabelTest marca os pods de teste com o UID do teste. A trava de config/tests só deixa o
	// operador criar e apagar pods com ela.
	LabelTest = "netpol.luizfao.github.io/test"

	// neverReady é uma condição que ninguém preenche: o pod nunca fica pronto e por isso não
	// recebe tráfego dos Services da aplicação, mesmo com as labels dela.
	neverReady = "netpol.luizfao.github.io/never"

	// As policies de um pod novo podem levar alguns segundos para valer.
	settle = 10 * time.Second
	// PodLifetime encerra os pods mesmo que o operador pare no meio.
	PodLifetime = 10 * time.Minute
)

// PodOptions descreve um pod de teste.
type PodOptions struct {
	Namespace, Name, TestUID string
	Labels                   map[string]string
	Image                    string
	PullPolicy               corev1.PullPolicy
	Owner                    *metav1.OwnerReference
	// Targets vazio cria o pod que escuta.
	Targets string
}

// NewPod monta um pod sem token, sem volumes e aceito pelo perfil "restricted".
func NewPod(o PodOptions) *corev1.Pod {
	args := []string{Command, "--serve"}
	if o.Targets != "" {
		args = []string{Command, "--delay=" + settle.String(), "--targets=" + o.Targets}
	}
	l := map[string]string{}
	maps.Copy(l, o.Labels)
	l[LabelTest] = o.TestUID
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: o.Namespace, Name: o.Name, Labels: l},
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyNever,
			AutomountServiceAccountToken:  ptr.To(false),
			EnableServiceLinks:            ptr.To(false),
			ActiveDeadlineSeconds:         ptr.To(int64(PodLifetime.Seconds())),
			TerminationGracePeriodSeconds: ptr.To(int64(1)),
			ReadinessGates:                []corev1.PodReadinessGate{{ConditionType: neverReady}},
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot:   ptr.To(true),
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Containers: []corev1.Container{{
				Name: "teste", Image: o.Image, ImagePullPolicy: o.PullPolicy,
				Command: []string{"/manager"}, Args: args,
				SecurityContext: &corev1.SecurityContext{
					AllowPrivilegeEscalation: ptr.To(false),
					ReadOnlyRootFilesystem:   ptr.To(true),
					Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
				},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("32Mi")},
					Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
				},
			}},
		},
	}
	if o.Owner != nil {
		// Com um dono controlador, nenhum ReplicaSet adota o pod por causa das labels.
		pod.OwnerReferences = []metav1.OwnerReference{*o.Owner}
	}
	return pod
}
