package install

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	discoveryclient "k8s.io/client-go/discovery"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

const (
	fieldOwner = client.FieldOwner(managedBy)
	// resync refaz o que alguém apagou ou mudou. Só o Deployment é observado, para o instalador
	// não precisar ler o cluster inteiro.
	resync = time.Minute
	// replaceDelay dá tempo para a remoção de um Deployment antigo terminar.
	replaceDelay = 2 * time.Second

	flowCollectorAPI = "flows.netobserv.io/v1beta2"

	// ObservabilityURL é a página de instalação do Network Observability.
	ObservabilityURL = "https://docs.redhat.com/pt-br/documentation/openshift_container_platform/4.22/html/network_observability/installing-network-observability-operators"
	// DiscoveryGuideURL é o guia de como ligar o Network Observability ao operador.
	DiscoveryGuideURL = "https://github.com/luizfao/netpol-operator/blob/main/docs/descoberta.md#instalar"
)

// Reconciler mantém no cluster o que o NetPolOperator pede.
type Reconciler struct {
	// Client lê do cache só NetPolOperator e o Deployment; o resto vai por Live.
	Client client.Client
	Live   client.Reader
	// Discovery diz se a API do Network Observability existe.
	Discovery discoveryclient.ServerResourcesInterface
	Namespace string
	Images    Images
}

// problem é uma falha que a pessoa precisa resolver, com o motivo mostrado no status.
type problem struct{ reason, message string }

func (p *problem) Error() string { return p.message }

// Reconcile aplica as opções e atualiza o status.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var in v1alpha1.NetPolOperator
	if err := r.Client.Get(ctx, req.NamespacedName, &in); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !in.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil // os objetos têm o NetPolOperator como dono e saem com ele
	}
	before := in.DeepCopy()
	result := ctrl.Result{RequeueAfter: resync}
	replacing, err := r.install(ctx, &in)
	available := metav1.Condition{Type: v1alpha1.ConditionAvailable, ObservedGeneration: in.Generation}
	var p *problem
	switch {
	case errors.As(err, &p):
		available.Status, available.Reason, available.Message = metav1.ConditionFalse, p.reason, p.message
		err = nil // tentar de novo antes do resync não resolve
	case err != nil:
		available.Status, available.Reason, available.Message = metav1.ConditionFalse, "InstallFailed", err.Error()
	case replacing:
		available.Status, available.Reason, available.Message = metav1.ConditionFalse, "Replacing", "Substituindo a instalação feita por manifestos."
		result.RequeueAfter = replaceDelay
	default:
		if available.Status, available.Reason, available.Message, err = r.rollout(ctx); err != nil {
			return ctrl.Result{}, err
		}
	}
	meta.SetStatusCondition(&in.Status.Conditions, available)
	if err := r.trafficSource(&in); err != nil {
		return ctrl.Result{}, err
	}
	in.Status.ObservedGeneration = in.Generation
	if patchErr := r.Client.Status().Patch(ctx, &in, client.MergeFrom(before)); patchErr != nil {
		return ctrl.Result{}, errors.Join(err, client.IgnoreNotFound(patchErr))
	}
	return result, err
}

// install cria e retira objetos. Devolve true enquanto espera sair um Deployment que não é dele.
func (r *Reconciler) install(ctx context.Context, in *v1alpha1.NetPolOperator) (bool, error) {
	if err := r.checkNamespace(ctx); err != nil {
		return false, err
	}
	networks, err := r.podNetworks(ctx)
	if err != nil {
		return false, err
	}
	plan, err := Render(&in.Spec, r.Namespace, r.Images, networks)
	if err != nil {
		return false, err
	}
	if in.Spec.Storage {
		if err := r.checkStorage(ctx, in.Spec.StorageClassName); err != nil {
			return false, err
		}
	}
	if err := r.ensureSecrets(ctx, in); err != nil {
		return false, err
	}
	in.Status.URL = ""
	for _, u := range plan.Apply {
		if u.GetKind() == kindPVC {
			if err := r.ensureVolume(ctx, u); err != nil {
				return false, err
			}
			continue
		}
		u.SetOwnerReferences([]metav1.OwnerReference{ownerOf(in)})
		switch u.GetKind() {
		case kindDeployment:
			if waiting, err := r.replaceForeign(ctx, in); waiting || err != nil {
				return waiting, err
			}
		case kindRoleBinding, kindClusterRoleBinding:
			if err := r.dropOldBinding(ctx, u); err != nil {
				return false, err
			}
		}
		if err := r.apply(ctx, u); err != nil {
			if u.GetName() == ovnBinding && apierrors.IsNotFound(err) {
				return false, &problem{"OVNKubernetesMissing", "O painel de efetividade exige OVN-Kubernetes, e o namespace " +
					u.GetNamespace() + " não existe. Desligue effectivenessPanel."}
			}
			return false, fmt.Errorf("aplicar %s %s: %w", u.GetKind(), u.GetName(), err)
		}
		if u.GetKind() == kindRoute {
			if host, _, _ := unstructured.NestedString(u.Object, "spec", "host"); host != "" {
				in.Status.URL = "https://" + host
			}
		}
	}
	for _, u := range plan.Remove {
		if err := client.IgnoreNotFound(r.Client.Delete(ctx, u)); err != nil {
			return false, fmt.Errorf("retirar %s %s: %w", u.GetKind(), u.GetName(), err)
		}
	}
	return false, nil
}

// checkNamespace recusa um namespace com outras aplicações, como openshift-operators: o isolamento
// vale para todos os pods dele e as deixaria sem rede.
func (r *Reconciler) checkNamespace(ctx context.Context) error {
	var list appsv1.DeploymentList
	if err := r.Live.List(ctx, &list, client.InNamespace(r.Namespace)); err != nil {
		return err
	}
	for i := range list.Items {
		if n := list.Items[i].Name; n != operatorName && n != installerAccount {
			return &problem{"SharedNamespace", "O namespace " + r.Namespace + " tem outra aplicação, " + n + ", que ficaria sem rede: " +
				"o NetPol Operator isola todos os pods do namespace dele. Reinstale-o em um namespace só dele, como " + manifestNamespace + "."}
		}
	}
	return nil
}

// podNetworks lê do OpenShift as redes dos pods. Durante uma migração de rede, status e spec
// diferem; valem as duas. Sem essa API, não há o que excluir.
func (r *Reconciler) podNetworks(ctx context.Context) ([]netip.Prefix, error) {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(schema.GroupVersionKind{Group: "config.openshift.io", Version: "v1", Kind: "Network"})
	if err := r.Live.Get(ctx, client.ObjectKey{Name: "cluster"}, u); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("ler a rede do cluster: %w", err)
	}
	var out []netip.Prefix
	for _, part := range []string{"status", "spec"} {
		l, _, _ := unstructured.NestedSlice(u.Object, part, "clusterNetwork")
		for _, e := range l {
			m, _ := e.(map[string]any)
			cidr, _ := m["cidr"].(string)
			n, err := netip.ParsePrefix(cidr)
			if err != nil {
				return nil, fmt.Errorf("rede dos pods %q: %w", cidr, err)
			}
			out = append(out, n)
		}
	}
	return out, nil
}

func (r *Reconciler) apply(ctx context.Context, u *unstructured.Unstructured) error {
	return r.Client.Apply(ctx, client.ApplyConfigurationFromUnstructured(u), fieldOwner, client.ForceOwnership)
}

// ownerOf não marca o NetPolOperator como controlador: se ele for recriado antes de o antigo sair,
// os dois convivem na lista de donos por um instante.
func ownerOf(in *v1alpha1.NetPolOperator) metav1.OwnerReference {
	return metav1.OwnerReference{APIVersion: v1alpha1.GroupVersion.String(), Kind: "NetPolOperator", Name: in.Name, UID: in.UID}
}

func ownedBy(obj metav1.Object, in *v1alpha1.NetPolOperator) bool {
	return slices.ContainsFunc(obj.GetOwnerReferences(), func(o metav1.OwnerReference) bool { return o.UID == in.UID })
}

// replaceForeign apaga o Deployment de uma instalação por manifestos. Aplicar por cima manteria
// os volumes e argumentos que as opções desligam.
func (r *Reconciler) replaceForeign(ctx context.Context, in *v1alpha1.NetPolOperator) (bool, error) {
	var d appsv1.Deployment
	err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: operatorName}, &d)
	if err != nil || ownedBy(&d, in) {
		return false, client.IgnoreNotFound(err)
	}
	return true, client.IgnoreNotFound(r.Client.Delete(ctx, &d, client.PropagationPolicy(metav1.DeletePropagationForeground)))
}

// dropOldBinding apaga uma associação que aponta para outro papel, porque roleRef não muda.
func (r *Reconciler) dropOldBinding(ctx context.Context, u *unstructured.Unstructured) error {
	current := &unstructured.Unstructured{}
	current.SetGroupVersionKind(u.GroupVersionKind())
	if err := r.Live.Get(ctx, client.ObjectKeyFromObject(u), current); err != nil {
		return client.IgnoreNotFound(err)
	}
	ref := func(o *unstructured.Unstructured) string {
		kind, _, _ := unstructured.NestedString(o.Object, "roleRef", "kind")
		name, _, _ := unstructured.NestedString(o.Object, "roleRef", "name")
		return kind + "/" + name
	}
	if ref(current) == ref(u) {
		return nil
	}
	return client.IgnoreNotFound(r.Client.Delete(ctx, current))
}

// checkStorage avisa antes de criar um operador que ficaria esperando um volume impossível.
func (r *Reconciler) checkStorage(ctx context.Context, class string) error {
	err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: pvcName}, &corev1.PersistentVolumeClaim{})
	if !apierrors.IsNotFound(err) {
		return err // o volume já existe, ou não deu para saber
	}
	var classes storagev1.StorageClassList
	if err := r.Live.List(ctx, &classes); err != nil {
		return err
	}
	for i := range classes.Items {
		c := &classes.Items[i]
		if class == c.Name || class == "" && c.Annotations["storageclass.kubernetes.io/is-default-class"] == "true" {
			return nil
		}
	}
	if class != "" {
		return &problem{"StorageClassNotFound", "A StorageClass " + class + " não existe."}
	}
	return &problem{"NoDefaultStorageClass", "O cluster não tem uma StorageClass padrão. Preencha storageClassName ou desligue storage."}
}

// ensureVolume cria o volume e o aumenta quando pedido. Ele não tem dono: a auditoria sobrevive à
// remoção do operador.
func (r *Reconciler) ensureVolume(ctx context.Context, u *unstructured.Unstructured) error {
	var want, have corev1.PersistentVolumeClaim
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &want); err != nil {
		return err
	}
	err := r.Live.Get(ctx, client.ObjectKeyFromObject(&want), &have)
	if apierrors.IsNotFound(err) {
		return r.Client.Create(ctx, &want)
	}
	if err != nil {
		return err
	}
	size := want.Spec.Resources.Requests[corev1.ResourceStorage]
	if size.Cmp(have.Spec.Resources.Requests[corev1.ResourceStorage]) <= 0 {
		return nil
	}
	before := have.DeepCopy()
	have.Spec.Resources.Requests[corev1.ResourceStorage] = size
	if err := r.Client.Patch(ctx, &have, client.MergeFrom(before)); apierrors.IsForbidden(err) || apierrors.IsInvalid(err) {
		return &problem{"StorageResizeRefused", "O volume não pôde ser aumentado: " + err.Error()}
	} else if err != nil {
		return err
	}
	return nil
}

// ensureSecrets cria os segredos que faltam. O instalador não lê nem altera nenhum: se já existe,
// a criação falha e o valor continua o mesmo.
func (r *Reconciler) ensureSecrets(ctx context.Context, in *v1alpha1.NetPolOperator) error {
	secrets := []struct {
		wanted    bool
		name, key string
		bytes     int
	}{
		{in.Spec.WebInterface, cookieSecret, "cookie", 16},
		{in.Spec.TrafficDiscovery, tokenSecret, "token", 32},
	}
	for _, s := range secrets {
		if !s.wanted {
			continue
		}
		raw := make([]byte, s.bytes)
		if _, err := rand.Read(raw); err != nil {
			return err
		}
		err := r.Client.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: r.Namespace, Name: s.name,
				Labels: map[string]string{managedByLabel: managedBy}, OwnerReferences: []metav1.OwnerReference{ownerOf(in)}},
			Data: map[string][]byte{s.key: []byte(hex.EncodeToString(raw))},
		})
		if client.IgnoreAlreadyExists(err) != nil {
			return fmt.Errorf("criar o Secret %s: %w", s.name, err)
		}
	}
	return nil
}

func (r *Reconciler) rollout(ctx context.Context) (metav1.ConditionStatus, string, string, error) {
	var d appsv1.Deployment
	if err := r.Live.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: operatorName}, &d); err != nil {
		return "", "", "", err
	}
	if d.Status.ObservedGeneration < d.Generation || d.Status.UpdatedReplicas < 1 || d.Status.AvailableReplicas < 1 {
		return metav1.ConditionFalse, "Starting", "O operador está iniciando. Se demorar, veja os pods em " + r.Namespace + ".", nil
	}
	return metav1.ConditionTrue, "Running", "O operador está no ar com as opções escolhidas.", nil
}

func (r *Reconciler) trafficSource(in *v1alpha1.NetPolOperator) error {
	if !in.Spec.TrafficDiscovery {
		meta.RemoveStatusCondition(&in.Status.Conditions, v1alpha1.ConditionTrafficSource)
		return nil
	}
	c := metav1.Condition{Type: v1alpha1.ConditionTrafficSource, ObservedGeneration: in.Generation,
		Status: metav1.ConditionTrue, Reason: "NetworkObservabilityInstalled",
		Message: "O Network Observability está instalado. Se ainda não o fez, configure o envio, a rede e o filtro de namespaces no FlowCollector: " + DiscoveryGuideURL}
	if _, err := r.Discovery.ServerResourcesForGroupVersion(flowCollectorAPI); apierrors.IsNotFound(err) {
		c.Status, c.Reason = metav1.ConditionFalse, "NetworkObservabilityMissing"
		c.Message = "A descoberta de tráfego precisa do operador Network Observability, da Red Hat. Instale-o: " + ObservabilityURL +
			" e depois configure o FlowCollector: " + DiscoveryGuideURL
	} else if err != nil {
		return err
	}
	meta.SetStatusCondition(&in.Status.Conditions, c)
	return nil
}

// SetupWithManager registra o controlador.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("netpoloperator").
		For(&v1alpha1.NetPolOperator{}).
		Watches(&appsv1.Deployment{}, handler.EnqueueRequestForOwner(mgr.GetScheme(), mgr.GetRESTMapper(), &v1alpha1.NetPolOperator{})).
		Complete(r)
}
