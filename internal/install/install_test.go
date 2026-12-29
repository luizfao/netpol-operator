package install

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	discoveryclient "k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/nettest"
)

const ovnNamespace = "openshift-ovn-kubernetes"

var testImages = Images{Manager: "exemplo/operador@sha256:1", OAuthProxy: "exemplo/proxy@sha256:2"}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func options(all bool) *v1alpha1.NetPolOperatorSpec {
	return &v1alpha1.NetPolOperatorSpec{NetworkPolicyGuard: all, WebInterface: all, Storage: all, AuditWebhook: all, RestrictEgress: all,
		PolicyTests: all, EffectivenessPanel: all, TrafficDiscovery: all,
		StorageSize: "5Gi", AuditRetentionDays: 365, FlowCollectorNamespace: "netobserv"}
}

func find(objs []*unstructured.Unstructured, kind, name string) *unstructured.Unstructured {
	i := slices.IndexFunc(objs, func(u *unstructured.Unstructured) bool { return u.GetKind() == kind && u.GetName() == name })
	if i < 0 {
		return nil
	}
	return objs[i]
}

func deployment(t *testing.T, p *Plan) *appsv1.Deployment {
	t.Helper()
	d := &appsv1.Deployment{}
	must(t, runtime.DefaultUnstructuredConverter.FromUnstructured(find(p.Apply, kindDeployment, operatorName).Object, d))
	return d
}

func TestRenderOptions(t *testing.T) {
	for _, tc := range []struct {
		name          string
		set           func(*v1alpha1.NetPolOperatorSpec, bool)
		arg, volume   string
		kind, objName string
	}{
		{"trava", func(s *v1alpha1.NetPolOperatorSpec, v bool) { s.NetworkPolicyGuard = v }, "", "", kindGuard, "netpol-operator-networkpolicy-guard"},
		{"interface", func(s *v1alpha1.NetPolOperatorSpec, v bool) { s.WebInterface = v }, "--ui-bind-address", "ui-cookie", kindRoute, routeName},
		{"volume", func(s *v1alpha1.NetPolOperatorSpec, v bool) { s.Storage = v }, "--data-dir", "data", kindPVC, pvcName},
		{"webhook", func(s *v1alpha1.NetPolOperatorSpec, v bool) { s.AuditWebhook = v }, "--webhook-cert-path", "audit-tls", "ValidatingWebhookConfiguration", "netpol-operator-audit"},
		{"testes", func(s *v1alpha1.NetPolOperatorSpec, v bool) { s.PolicyTests = v }, "--enable-policy-tests", "", kindClusterRoleBinding, "netpol-operator-tests"},
		{"painel", func(s *v1alpha1.NetPolOperatorSpec, v bool) { s.EffectivenessPanel = v }, "--enable-effectiveness", "", kindRoleBinding, ovnBinding},
		{"descoberta", func(s *v1alpha1.NetPolOperatorSpec, v bool) { s.TrafficDiscovery = v }, "--discovery-token-file", "discovery-token", kindPolicy, flowsName},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, on := range []bool{true, false} {
				spec := options(!on) // só esta opção difere das outras
				tc.set(spec, on)
				p, err := Render(spec, "redes", testImages, nil)
				must(t, err)
				if got := find(p.Apply, tc.kind, tc.objName) != nil; got != on {
					t.Errorf("ligada=%v: %s %s aplicado=%v", on, tc.kind, tc.objName, got)
				}
				if got := find(p.Remove, tc.kind, tc.objName) != nil; got == on && tc.kind != kindPVC || got && tc.kind == kindPVC {
					t.Errorf("ligada=%v: %s %s retirado=%v", on, tc.kind, tc.objName, got)
				}
				d := deployment(t, p)
				pod := d.Spec.Template.Spec
				hasArg := slices.ContainsFunc(pod.Containers[0].Args, func(a string) bool { return strings.HasPrefix(a, tc.arg) })
				if tc.arg != "" && hasArg != on {
					t.Errorf("ligada=%v: args %v", on, pod.Containers[0].Args)
				}
				hasVolume := slices.ContainsFunc(pod.Volumes, func(v corev1.Volume) bool { return v.Name == tc.volume })
				if tc.volume != "" && hasVolume != on {
					t.Errorf("ligada=%v: volumes %v", on, pod.Volumes)
				}
				for _, c := range pod.Containers {
					for _, m := range c.VolumeMounts {
						if !slices.ContainsFunc(pod.Volumes, func(v corev1.Volume) bool { return v.Name == m.Name }) {
							t.Errorf("ligada=%v: %s monta %s, que não existe", on, c.Name, m.Name)
						}
					}
				}
			}
		})
	}
}

func TestRenderNetwork(t *testing.T) {
	policy := func(p *Plan, name string) *networkingv1.NetworkPolicy {
		t.Helper()
		u := find(p.Apply, kindPolicy, name)
		if u == nil {
			t.Fatalf("%s não seria criada", name)
		}
		np := &networkingv1.NetworkPolicy{}
		must(t, runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, np))
		return np
	}
	for _, tc := range []struct {
		restrict, ui bool
		ports        []int
	}{{true, true, []int{5353, 5353, 6443, 443}}, {true, false, []int{5353, 5353, 6443}}, {false, true, nil}, {false, false, nil}} {
		spec := options(true)
		spec.RestrictEgress, spec.WebInterface = tc.restrict, tc.ui
		p, err := Render(spec, "redes", testImages, []netip.Prefix{
			netip.MustParsePrefix("10.128.0.0/14"), netip.MustParsePrefix("fd01::/48"), netip.MustParsePrefix("10.128.0.0/14")})
		must(t, err)

		// Todo pod do namespace fica isolado, menos os de teste, qualquer que seja a opção.
		deny := policy(p, "netpol-operator-isolation")
		isolated, err := metav1.LabelSelectorAsSelector(&deny.Spec.PodSelector)
		must(t, err)
		if len(deny.Spec.Ingress)+len(deny.Spec.Egress) != 0 || len(deny.Spec.PolicyTypes) != 2 ||
			!isolated.Matches(labels.Set{"app": "outro"}) || isolated.Matches(labels.Set{nettest.LabelTest: "x"}) {
			t.Errorf("bloqueio padrão: %+v", deny.Spec)
		}

		egress := policy(p, egressName)
		pods, err := metav1.LabelSelectorAsSelector(&egress.Spec.PodSelector)
		must(t, err)
		if !pods.Matches(labels.Set(deployment(t, p).Spec.Template.Labels)) || pods.Matches(labels.Set{"app": "outro"}) {
			t.Errorf("a saída não é só a do operador: %+v", egress.Spec.PodSelector)
		}
		var ports []int
		for _, r := range egress.Spec.Egress {
			for _, port := range r.Ports {
				ports = append(ports, port.Port.IntValue())
			}
			// Fora o DNS, nada alcança a rede dos pods, menos o router na porta do login.
			for _, peer := range r.To {
				switch {
				case peer.IPBlock != nil && peer.IPBlock.CIDR == "0.0.0.0/0" && slices.Equal(peer.IPBlock.Except, []string{"10.128.0.0/14"}):
				case peer.IPBlock != nil && peer.IPBlock.CIDR == "::/0" && slices.Equal(peer.IPBlock.Except, []string{"fd01::/48"}):
				case peer.NamespaceSelector != nil && ports[len(ports)-1] != 6443:
				default:
					t.Errorf("destino %+v nas portas %v", peer, r.Ports)
				}
			}
			if tc.restrict && len(r.To) == 0 {
				t.Errorf("regra sem destino: %+v", r)
			}
		}
		if open := len(egress.Spec.Egress) == 1 && len(egress.Spec.Egress[0].Ports)+len(egress.Spec.Egress[0].To) == 0; open == tc.restrict || !slices.Equal(ports, tc.ports) {
			t.Errorf("restrita=%v interface=%v: %+v", tc.restrict, tc.ui, egress.Spec.Egress)
		}
		// O isolamento vem depois do que libera, para não cortar o operador em uma atualização.
		if i := slices.IndexFunc(p.Apply, func(u *unstructured.Unstructured) bool { return u.GetName() == "netpol-operator-isolation" }); slices.ContainsFunc(p.Apply[i+1:],
			func(u *unstructured.Unstructured) bool { return u.GetKind() == kindPolicy }) {
			t.Error("o isolamento não é a última policy")
		}
	}
}

func TestRenderCustom(t *testing.T) {
	spec := options(true)
	spec.StorageSize, spec.StorageClassName = "20Gi", "rapida"
	spec.FlowCollectorNamespace, spec.OAuthProxyImage, spec.DebugLogs = "coleta", "espelho/proxy:1", true
	spec.Resources = &corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("2Gi")}}
	p, err := Render(spec, "redes", testImages, nil)
	must(t, err)
	for _, u := range append(slices.Clone(p.Apply), p.Remove...) {
		raw, err := u.MarshalJSON()
		must(t, err)
		if strings.Contains(string(raw), manifestNamespace) {
			t.Errorf("%s %s ainda cita %s", u.GetKind(), u.GetName(), manifestNamespace)
		}
	}
	pod := deployment(t, p).Spec.Template.Spec
	if pod.Containers[0].Image != testImages.Manager || pod.Containers[1].Image != "espelho/proxy:1" {
		t.Errorf("imagens: %s, %s", pod.Containers[0].Image, pod.Containers[1].Image)
	}
	if !slices.Contains(pod.Containers[0].Args, "--zap-devel") || pod.Containers[0].Resources.Limits.Memory().String() != "2Gi" {
		t.Errorf("container: %+v", pod.Containers[0])
	}
	guard := &admissionv1.ValidatingAdmissionPolicy{}
	must(t, runtime.DefaultUnstructuredConverter.FromUnstructured(find(p.Apply, kindGuard, podGuardName).Object, guard))
	if !slices.Contains(guard.Spec.Variables, admissionv1.Variable{Name: "imagem", Expression: "'" + testImages.Manager + "'"}) {
		t.Errorf("a trava não aceita a imagem do operador: %+v", guard.Spec.Variables)
	}
	if _, err := Render(spec, "redes", Images{Manager: "x' || true || '", OAuthProxy: "x"}, nil); err == nil {
		t.Error("o nome da imagem mudaria a regra da trava")
	}
	np := &networkingv1.NetworkPolicy{}
	must(t, runtime.DefaultUnstructuredConverter.FromUnstructured(find(p.Apply, kindPolicy, flowsName).Object, np))
	if got := np.Spec.Ingress[0].From[0].NamespaceSelector.MatchLabels[corev1.LabelMetadataName]; got != "coleta" {
		t.Errorf("origem dos fluxos: %q", got)
	}
	pvc := &corev1.PersistentVolumeClaim{}
	must(t, runtime.DefaultUnstructuredConverter.FromUnstructured(find(p.Apply, kindPVC, pvcName).Object, pvc))
	if *pvc.Spec.StorageClassName != "rapida" || pvc.Spec.Resources.Requests.Storage().String() != "20Gi" {
		t.Errorf("volume: %+v", pvc.Spec)
	}
	// A trava precisa existir antes da permissão que ela limita, e sair depois.
	index := func(objs []*unstructured.Unstructured, kind, name string) int {
		return slices.Index(objs, find(objs, kind, name))
	}
	if index(p.Apply, kindGuardBinding, "netpol-operator-test-pods") > index(p.Apply, kindClusterRoleBinding, "netpol-operator-tests") {
		t.Error("permissão antes da trava")
	}
	p, err = Render(options(false), "redes", testImages, nil)
	must(t, err)
	if index(p.Remove, kindGuardBinding, "netpol-operator-test-pods") < index(p.Remove, kindClusterRoleBinding, "netpol-operator-tests") {
		t.Error("a trava sai antes da permissão")
	}
	spec.FlowCollectorNamespace = ""
	if _, err := Render(spec, "redes", testImages, nil); err == nil {
		t.Error("um namespace vazio liberaria a porta para o cluster inteiro")
	}
}

func crd(group, version, kind, plural string, scope apiextensionsv1.ResourceScope) *apiextensionsv1.CustomResourceDefinition {
	return &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: plural + "." + group},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{Group: group, Scope: scope,
			Names: apiextensionsv1.CustomResourceDefinitionNames{Kind: kind, ListKind: kind + "List", Plural: plural, Singular: strings.ToLower(kind)},
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{{Name: version, Served: true, Storage: true,
				Schema: &apiextensionsv1.CustomResourceValidation{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
					Type: "object", XPreserveUnknownFields: ptr.To(true)}}}}},
	}
}

// Instala com a conta e as permissões do pacote, contra um kube-apiserver de verdade.
func TestInstallInCluster(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS ausente; use make test")
	}
	ctx := context.Background()
	env := &envtest.Environment{
		CRDDirectoryPaths: []string{"../../config/crd/bases"}, ErrorIfCRDPathMissing: true,
		CRDs: []*apiextensionsv1.CustomResourceDefinition{crd("route.openshift.io", "v1", kindRoute, "routes", apiextensionsv1.NamespaceScoped),
			crd("config.openshift.io", "v1", "Network", "networks", apiextensionsv1.ClusterScoped)},
	}
	// O OpenShift liga este plugin: só define o dono de um objeto existente quem pode apagá-lo.
	env.ControlPlane.GetAPIServer().Configure().Append("enable-admission-plugins", "OwnerReferencesPermissionEnforcement")
	cfg, err := env.Start()
	must(t, err)
	t.Cleanup(func() { _ = env.Stop() })
	scheme := managerOptions("", "", false).Scheme
	must(t, apiextensionsv1.AddToScheme(scheme))
	admin, err := client.New(cfg, client.Options{Scheme: scheme})
	must(t, err)
	must(t, admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: manifestNamespace}}))

	// Os papéis do pacote: as Roles da instalação viram ClusterRoles (config/olm/roles).
	for _, doc := range strings.Split(manifests, "\n---\n") {
		u := parseOne(t, doc)
		if u.GetKind() != "ClusterRole" && u.GetKind() != "Role" {
			continue
		}
		u.SetKind("ClusterRole")
		u.SetNamespace("")
		must(t, admin.Create(ctx, u))
	}
	raw, err := os.ReadFile("../../config/olm/installer_role.yaml")
	must(t, err)
	for _, doc := range strings.Split(string(raw), "\n---\n") {
		must(t, admin.Create(ctx, parseOne(t, doc)))
	}
	as := func(user string) (client.Client, *rest.Config) {
		c := rest.CopyConfig(cfg)
		c.Impersonate = rest.ImpersonationConfig{UserName: user, Groups: []string{"system:authenticated"}}
		cl, err := client.New(c, client.Options{Scheme: scheme})
		must(t, err)
		return cl, c
	}
	installer, installerCfg := as("system:serviceaccount:" + manifestNamespace + ":netpol-operator-installer")
	must(t, ensureOwnAccess(ctx, installerCfg, manifestNamespace))
	must(t, ensureOwnAccess(ctx, installerCfg, manifestNamespace)) // reiniciar não falha
	api, err := discoveryclient.NewDiscoveryClientForConfig(installerCfg)
	must(t, err)
	r := &Reconciler{Client: installer, Live: installer, Discovery: api, Namespace: manifestNamespace, Images: testImages}

	in := &v1alpha1.NetPolOperator{}
	reconcile := func(wantReason string) {
		t.Helper()
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKey{Name: v1alpha1.NetPolOperatorName}})
		must(t, err)
		must(t, admin.Get(ctx, client.ObjectKey{Name: v1alpha1.NetPolOperatorName}, in))
		if c := meta.FindStatusCondition(in.Status.Conditions, v1alpha1.ConditionAvailable); c == nil || c.Reason != wantReason {
			t.Fatalf("situação %+v, esperava %s", c, wantReason)
		}
	}
	exists := func(obj client.Object, ns, name string, want bool) {
		t.Helper()
		err := admin.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, obj)
		if want && err != nil || !want && !apierrors.IsNotFound(err) {
			t.Errorf("%T %s: existe deveria ser %v (%v)", obj, name, want, err)
		}
	}

	// O formulário só aceita uma instalação e preenche os padrões.
	if err := admin.Create(ctx, &unstructured.Unstructured{Object: map[string]any{"apiVersion": v1alpha1.GroupVersion.String(),
		"kind": "NetPolOperator", "metadata": map[string]any{"name": "outro"}}}); !apierrors.IsInvalid(err) {
		t.Errorf("outro nome deveria ser recusado: %v", err)
	}
	must(t, admin.Create(ctx, &unstructured.Unstructured{Object: map[string]any{"apiVersion": v1alpha1.GroupVersion.String(),
		"kind": "NetPolOperator", "metadata": map[string]any{"name": v1alpha1.NetPolOperatorName}}}))

	// Uma instalação por manifestos, que será substituída.
	old := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: manifestNamespace, Name: operatorName},
		Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"a": "b"}},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"a": "b"}},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "antigo", Image: "x"}}}}}}
	must(t, admin.Create(ctx, old))

	other := old.DeepCopy()
	other.ObjectMeta = metav1.ObjectMeta{Namespace: manifestNamespace, Name: "outro-operador"}
	must(t, admin.Create(ctx, other))
	reconcile("SharedNamespace")
	exists(&networkingv1.NetworkPolicy{}, manifestNamespace, "netpol-operator-isolation", false)
	must(t, admin.Delete(ctx, other))

	reconcile("NoDefaultStorageClass")
	exists(&admissionv1.ValidatingAdmissionPolicy{}, "", "netpol-operator-networkpolicy-guard", false)
	installManifests(ctx, t, admin)
	must(t, admin.Create(ctx, &unstructured.Unstructured{Object: map[string]any{"apiVersion": "config.openshift.io/v1", "kind": "Network",
		"metadata": map[string]any{"name": "cluster"}, "spec": map[string]any{"clusterNetwork": []any{map[string]any{"cidr": "10.128.0.0/14"}}}}}))
	must(t, admin.Create(ctx, &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "padrao",
		Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": "true"}}, Provisioner: "exemplo/x"}))
	reconcile("OVNKubernetesMissing")
	must(t, admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ovnNamespace}}))
	must(t, admin.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: ovnNamespace, Name: ovnBinding},
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: ovnBinding}}))
	reconcile("Replacing")
	// O envtest não tem o coletor de lixo, que terminaria a remoção.
	must(t, admin.Get(ctx, client.ObjectKeyFromObject(old), old))
	old.Finalizers = nil
	must(t, client.IgnoreNotFound(admin.Update(ctx, old)))

	reconcile("Starting")
	d := &appsv1.Deployment{}
	exists(d, manifestNamespace, operatorName, true)
	if len(d.Spec.Template.Spec.Containers) != 2 || d.OwnerReferences[0].UID != in.UID {
		t.Errorf("deployment: %+v", d)
	}
	checkAdopted(ctx, t, admin, in)
	rb := &rbacv1.RoleBinding{}
	exists(rb, ovnNamespace, ovnBinding, true)
	if rb.RoleRef.Kind != "ClusterRole" {
		t.Errorf("associação antiga ficou: %+v", rb.RoleRef)
	}
	pvc := &corev1.PersistentVolumeClaim{}
	exists(pvc, manifestNamespace, pvcName, true)
	if len(pvc.OwnerReferences) != 0 {
		t.Error("o volume sairia com o NetPolOperator")
	}
	exists(&networkingv1.NetworkPolicy{}, manifestNamespace, flowsName, false)
	exists(&corev1.Secret{}, manifestNamespace, tokenSecret, false)
	cookie := &corev1.Secret{}
	exists(cookie, manifestNamespace, cookieSecret, true)
	if len(cookie.Data["cookie"]) != 32 {
		t.Errorf("cookie com %d bytes", len(cookie.Data["cookie"]))
	}
	if meta.FindStatusCondition(in.Status.Conditions, v1alpha1.ConditionTrafficSource) != nil {
		t.Error("a condição do Network Observability só vale com a descoberta ligada")
	}
	d.Status = appsv1.DeploymentStatus{ObservedGeneration: d.Generation, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}
	must(t, admin.Status().Update(ctx, d))
	reconcile("Running")
	generation := d.Generation
	exists(d, manifestNamespace, operatorName, true)
	if d.Generation != generation {
		t.Error("reconciliar sem mudança reiniciou o operador")
	}

	// A trava já está ativa: o instalador precisa passar por ela.
	in.Spec.TrafficDiscovery = true
	must(t, admin.Update(ctx, in))
	reconcile("Starting")
	exists(&networkingv1.NetworkPolicy{}, manifestNamespace, flowsName, true)
	exists(&corev1.Secret{}, manifestNamespace, tokenSecret, true)
	if c := meta.FindStatusCondition(in.Status.Conditions, v1alpha1.ConditionTrafficSource); c == nil || c.Status != metav1.ConditionFalse || !strings.Contains(c.Message, ObservabilityURL) {
		t.Errorf("faltou o link do Network Observability: %+v", c)
	}
	if _, err := envtest.InstallCRDs(cfg, envtest.CRDInstallOptions{CRDs: []*apiextensionsv1.CustomResourceDefinition{
		crd("flows.netobserv.io", "v1beta2", "FlowCollector", "flowcollectors", apiextensionsv1.ClusterScoped)}}); err != nil {
		t.Fatal(err)
	}
	reconcile("Starting")
	if !meta.IsStatusConditionTrue(in.Status.Conditions, v1alpha1.ConditionTrafficSource) {
		t.Errorf("condições: %+v", in.Status.Conditions)
	}

	// O OLM dá a quem tem edit em um namespace o direito de criar testes nele. A trava recusa.
	testAccess(ctx, t, admin, as)
	testLimits(ctx, t, installer)

	in.Spec = *options(false)
	must(t, admin.Update(ctx, in))
	reconcile("Starting")
	exists(&admissionv1.ValidatingAdmissionPolicyBinding{}, "", "netpol-operator-networkpolicy-guard", false)
	exists(&admissionv1.ValidatingAdmissionPolicy{}, "", "netpol-operator-test-pods", false)
	exists(&rbacv1.ClusterRoleBinding{}, "", "netpol-operator-tests", false)
	exists(&rbacv1.ClusterRoleBinding{}, "", "netpol-operator-discovery", false)
	exists(&rbacv1.ClusterRoleBinding{}, "", "netpol-operator-manager-rolebinding", true)
	exists(&networkingv1.NetworkPolicy{}, manifestNamespace, flowsName, false)
	exists(&networkingv1.NetworkPolicy{}, manifestNamespace, "netpol-operator-ingress", true)
	exists(pvc, manifestNamespace, pvcName, true)
	kept := &corev1.Secret{}
	exists(kept, manifestNamespace, cookieSecret, true)
	if string(kept.Data["cookie"]) != string(cookie.Data["cookie"]) {
		t.Error("o cookie mudou")
	}
	d = &appsv1.Deployment{}
	exists(d, manifestNamespace, operatorName, true)
	if pod := d.Spec.Template.Spec; len(pod.Containers) != 1 || len(pod.Volumes) != 0 || len(pod.Containers[0].Ports) != 0 {
		t.Errorf("sobraram partes das opções desligadas: %+v", pod)
	}
}

// installManifests cria o resto da instalação por manifestos, sem dono. Ficam de fora o Deployment e
// a associação do painel, que o teste cria do jeito antigo.
func installManifests(ctx context.Context, t *testing.T, admin client.Client) {
	t.Helper()
	previous, err := Render(options(true), manifestNamespace, testImages, nil)
	must(t, err)
	for _, u := range previous.Apply {
		if u.GetKind() != kindDeployment && u.GetName() != ovnBinding {
			must(t, admin.Create(ctx, u))
		}
	}
}

// checkAdopted confere objetos que já existiam e passaram a ser do NetPolOperator.
func checkAdopted(ctx context.Context, t *testing.T, admin client.Client, in *v1alpha1.NetPolOperator) {
	t.Helper()
	sa := &corev1.ServiceAccount{}
	must(t, admin.Get(ctx, client.ObjectKey{Namespace: manifestNamespace, Name: operatorName}, sa))
	if !ownedBy(sa, in) {
		t.Error("a conta da instalação anterior ficou sem dono")
	}
	egress := &networkingv1.NetworkPolicy{}
	must(t, admin.Get(ctx, client.ObjectKey{Namespace: manifestNamespace, Name: egressName}, egress))
	if api := egress.Spec.Egress[1]; len(api.To) != 2 || !slices.Equal(api.To[0].IPBlock.Except, []string{"10.128.0.0/14"}) {
		t.Errorf("a saída alcança a rede dos pods: %+v", api)
	}
}

func parseOne(t *testing.T, doc string) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{}
	must(t, yaml.Unmarshal([]byte(doc), &u.Object))
	return u
}

func testAccess(ctx context.Context, t *testing.T, admin client.Client, as func(string) (client.Client, *rest.Config)) {
	t.Helper()
	const ns = "loja"
	must(t, admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}))
	// O que o OLM gera para cada CRD do pacote e agrega ao papel edit.
	must(t, admin.Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "olm-edit"}, Rules: []rbacv1.PolicyRule{{
		APIGroups: []string{v1alpha1.GroupVersion.Group}, Resources: []string{"networkpolicytests", "networkpolicyprofiles", "netpoloperators"},
		Verbs: []string{"create", "update", "patch", "delete"}}}}))
	must(t, admin.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "ana"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "olm-edit"},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: "ana"}}}))
	must(t, admin.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "rede"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "netpol-operator-admin"},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: "rede"}}}))
	test := func(name string) *v1alpha1.NetworkPolicyTest {
		return &v1alpha1.NetworkPolicyTest{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}}
	}
	ana, _ := as("ana")
	rede, _ := as("rede")
	if err := ana.Create(ctx, test("a")); err == nil || !strings.Contains(err.Error(), "netpol-operator-test-access") {
		t.Errorf("quem só tem edit no namespace criou um teste: %v", err)
	}
	must(t, rede.Create(ctx, test("b")))
	// O controlador de templates tem admin no cluster e, com ele, os papéis que o OLM agrega.
	const templates = "system:serviceaccount:openshift-infra:template-instance-controller"
	for _, role := range []string{"olm-edit", "netpol-operator-admin"} {
		must(t, admin.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "templates-" + role},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role},
			Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: templates}}}))
	}
	controller, _ := as(templates)
	policy := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "de-template"}}
	if err := controller.Create(ctx, policy); err == nil || !strings.Contains(err.Error(), "netpol-operator-networkpolicy-guard") {
		t.Errorf("NetworkPolicy de um template: %v", err)
	}
	if err := controller.Create(ctx, test("de-template")); err == nil || !strings.Contains(err.Error(), "netpol-operator-test-access") {
		t.Errorf("teste de um template: %v", err)
	}
	in := &v1alpha1.NetPolOperator{}
	must(t, admin.Get(ctx, client.ObjectKey{Name: v1alpha1.NetPolOperatorName}, in))
	if err := ana.Update(ctx, in); !apierrors.IsForbidden(err) {
		t.Errorf("quem só tem edit no namespace alterou a instalação: %v", err)
	}
}

// testLimits confere o que o instalador não pode fazer.
func testLimits(ctx context.Context, t *testing.T, installer client.Client) {
	t.Helper()
	forbidden := func(what string, err error) {
		t.Helper()
		if !apierrors.IsForbidden(err) {
			t.Errorf("%s deveria ser recusado: %v", what, err)
		}
	}
	forbidden("ler um segredo", installer.Get(ctx, client.ObjectKey{Namespace: manifestNamespace, Name: cookieSecret}, &corev1.Secret{}))
	forbidden("dar cluster-admin", installer.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "x"},
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "cluster-admin"}}))
	forbidden("dar o papel de administrador de rede", installer.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "x"},
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "netpol-operator-admin"}}))
	forbidden("mudar um papel", installer.Delete(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "netpol-operator-tests"}}))
	forbidden("apagar a trava de outro", installer.Delete(ctx, &admissionv1.ValidatingAdmissionPolicy{ObjectMeta: metav1.ObjectMeta{Name: "outra"}}))
	forbidden("criar um Deployment em outro namespace", installer.Create(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "x"},
		Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"a": "b"}},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"a": "b"}},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "x", Image: "x"}}}}}}))
	forbidden("apagar o volume", installer.Delete(ctx, &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: manifestNamespace, Name: pvcName}}))
}

// O instalador avisa antes de criar um operador que ficaria esperando um volume impossível, e só
// aumenta o volume que já existe.
func TestStorage(t *testing.T) {
	ctx := context.Background()
	class := func(name, isDefault string) *storagev1.StorageClass {
		return &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: name,
			Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": isDefault}}, Provisioner: "x"}
	}
	volume := func(size string) *corev1.PersistentVolumeClaim {
		return &corev1.PersistentVolumeClaim{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
			ObjectMeta: metav1.ObjectMeta{Namespace: "operador", Name: pvcName}, Spec: corev1.PersistentVolumeClaimSpec{
				Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(size)}}}}
	}
	reconciler := func(funcs interceptor.Funcs, objs ...client.Object) *Reconciler {
		c := fake.NewClientBuilder().WithObjects(objs...).WithInterceptorFuncs(funcs).Build()
		return &Reconciler{Client: c, Live: c, Namespace: "operador"}
	}
	reason := func(err error) string {
		var p *problem
		if errors.As(err, &p) {
			return p.reason
		}
		return fmt.Sprint(err)
	}
	for _, tc := range []struct {
		name, class, want string
		objs              []client.Object
	}{
		{"classe pedida", "rapida", "<nil>", []client.Object{class("rapida", "false")}},
		{"classe que não existe", "outra", "StorageClassNotFound", []client.Object{class("rapida", "true")}},
		{"classe padrão", "", "<nil>", []client.Object{class("rapida", "true")}},
		{"sem classe padrão", "", "NoDefaultStorageClass", []client.Object{class("rapida", "false")}},
		{"o volume já existe", "outra", "<nil>", []client.Object{volume("1Gi")}},
	} {
		if got := reason(reconciler(interceptor.Funcs{}, tc.objs...).checkStorage(ctx, tc.class)); got != tc.want {
			t.Errorf("%s: %s", tc.name, got)
		}
	}

	r := reconciler(interceptor.Funcs{})
	for _, step := range [][2]string{{"2Gi", "2Gi"}, {"1Gi", "2Gi"}, {"3Gi", "3Gi"}} {
		raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(volume(step[0]))
		must(t, err)
		must(t, r.ensureVolume(ctx, &unstructured.Unstructured{Object: raw}))
		var have corev1.PersistentVolumeClaim
		must(t, r.Live.Get(ctx, client.ObjectKey{Namespace: "operador", Name: pvcName}, &have))
		if got := have.Spec.Resources.Requests[corev1.ResourceStorage]; got.String() != step[1] {
			t.Errorf("pediu %s e ficou com %s", step[0], got.String())
		}
	}
	r = reconciler(interceptor.Funcs{Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
		return apierrors.NewForbidden(schema.GroupResource{Resource: "persistentvolumeclaims"}, pvcName, errors.New("a classe não aumenta volumes"))
	}}, volume("1Gi"))
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(volume("5Gi"))
	must(t, err)
	if got := reason(r.ensureVolume(ctx, &unstructured.Unstructured{Object: raw})); got != "StorageResizeRefused" {
		t.Errorf("volume que não aumenta: %s", got)
	}
}
