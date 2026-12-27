/*
Licensed under the Apache License, Version 2.0 (the "License").
*/

package v1alpha1

import (
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// DefaultAnnotationKey é a anotação usada quando o perfil não define uma própria.
const DefaultAnnotationKey = "netpol.luizfao.github.io/profile"

// ProfileMode define se o operador altera o cluster ou só relata o que faria.
// +kubebuilder:validation:Enum=Enforce;DryRun
type ProfileMode string

const (
	// ModeEnforce aplica as policies.
	ModeEnforce ProfileMode = "Enforce"
	// ModeDryRun não altera nada no cluster; o status mostra o que seria feito.
	ModeDryRun ProfileMode = "DryRun"
)

// AnnotationTrigger permite ativar o perfil por uma anotação no namespace.
type AnnotationTrigger struct {
	// Chave da anotação.
	// +kubebuilder:default="netpol.luizfao.github.io/profile"
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=316
	// +optional
	Key string `json:"key,omitempty"`

	// Valor esperado. Vazio significa o nome do perfil.
	// Na anotação do namespace é possível listar vários valores separados por vírgula.
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[^,\s]*$`
	// +optional
	Value string `json:"value,omitempty"`
}

// ClusterEgressType é um destino cujos IPs o operador descobre em cada cluster.
// +kubebuilder:validation:Enum=ExternalNetworks;Routes;APIServer
type ClusterEgressType string

const (
	// EgressExternalNetworks libera 0.0.0.0/0 menos o próprio cluster: redes de pods, Services
	// e nós, VIPs e endpoints da API. A porta da API fica fechada em qualquer IP.
	EgressExternalNetworks ClusterEgressType = "ExternalNetworks"
	// EgressRoutes libera o router (rotas *.apps) nas portas 80 e 443.
	EgressRoutes ClusterEgressType = "Routes"
	// EgressAPIServer libera a API do cluster.
	EgressAPIServer ClusterEgressType = "APIServer"
)

// NodeMatch define como ExternalNetworks bloqueia os nós.
// +kubebuilder:validation:Enum=MachineNetwork;Individual
type NodeMatch string

const (
	// NodeMatchNetwork bloqueia a machineNetwork inteira.
	NodeMatchNetwork NodeMatch = "MachineNetwork"
	// NodeMatchIndividual bloqueia só o IP de cada nó.
	NodeMatchIndividual NodeMatch = "Individual"
)

// ClusterEgress é uma regra de saída calculada com os IPs do cluster em que o operador roda.
type ClusterEgress struct {
	Type ClusterEgressType `json:"type"`

	// Só para ExternalNetworks. MachineNetwork bloqueia a rede dos nós inteira, inclusive nós
	// futuros. Use Individual quando houver bancos ou outros serviços nessa mesma rede.
	// +kubebuilder:default=MachineNetwork
	// +optional
	NodeMatch NodeMatch `json:"nodeMatch,omitempty"`

	// IPs ou redes IPv4 que o operador não consegue descobrir, como um balanceador na frente dos nós.
	// Em ExternalNetworks são bloqueados; em Routes e APIServer são liberados.
	// +kubebuilder:validation:MaxItems=100
	// +listType=set
	// +optional
	AdditionalCIDRs []string `json:"additionalCIDRs,omitempty"`
}

// PolicyTemplate é uma NetworkPolicy que será criada em cada namespace do perfil.
type PolicyTemplate struct {
	// Nome da policy dentro do perfil. No namespace, o objeto se chama <perfil>.<nome>.
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`

	// Especificação padrão de NetworkPolicy do Kubernetes.
	Spec networkingv1.NetworkPolicySpec `json:"spec"`

	// Regras de saída somadas a spec.egress com os IPs descobertos neste cluster.
	// O operador as recalcula quando os nós ou os endereços mudam. Exige Egress em spec.policyTypes.
	// +kubebuilder:validation:MaxItems=3
	// +listType=map
	// +listMapKey=type
	// +optional
	ClusterEgress []ClusterEgress `json:"clusterEgress,omitempty"`
}

// NetworkPolicyProfileSpec descreve o perfil.
type NetworkPolicyProfileSpec struct {
	// Descrição livre, mostrada na interface.
	// +optional
	Description string `json:"description,omitempty"`

	// Namespaces em que o perfil vale: nomes exatos ou padrões com "*" em
	// qualquer posição, como "loja-*" ou "app-*-xyz".
	// "*" sozinho vale para todos os que não são de sistema.
	// +kubebuilder:validation:MaxItems=1000
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9*]([-a-z0-9*]*[a-z0-9*])?$`
	// +listType=set
	// +optional
	Namespaces []string `json:"namespaces,omitempty"`

	// Ativa o perfil também nos namespaces que tiverem esta anotação. Ausente, a anotação
	// não tem efeito; "annotation: {}" usa a chave e o valor padrão.
	// +optional
	Annotation *AnnotationTrigger `json:"annotation,omitempty"`

	// Enforce aplica as policies; DryRun só relata no status o que seria feito.
	// +kubebuilder:default=Enforce
	// +optional
	Mode ProfileMode `json:"mode,omitempty"`

	// Namespaces de sistema (default, openshift, kube-*, openshift-* e o do próprio operador)
	// em que este perfil pode atuar, além de serem escolhidos em namespaces ou pela anotação.
	// Aceita nomes exatos ou padrões com "*" em qualquer posição. Fora desta lista, nada é criado neles.
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9*]([-a-z0-9*]*[a-z0-9*])?$`
	// +listType=set
	// +optional
	AllowedSystemNamespaces []string `json:"allowedSystemNamespaces,omitempty"`

	// NetworkPolicies do perfil.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=100
	// +listType=map
	// +listMapKey=name
	Policies []PolicyTemplate `json:"policies"`
}

// NamespaceState é a situação do perfil em um namespace.
type NamespaceState string

const (
	// StateApplied: policies em dia.
	StateApplied NamespaceState = "Applied"
	// StateDryRun: perfil em modo de simulação.
	StateDryRun NamespaceState = "DryRun"
	// StateBlocked: namespace de sistema não liberado no perfil.
	StateBlocked NamespaceState = "Blocked"
	// StateNotFound: o perfil cita um namespace que não existe; vale assim que ele for criado.
	StateNotFound NamespaceState = "NotFound"
	// StateConflict: já existe uma NetworkPolicy com o mesmo nome que não é do operador.
	StateConflict NamespaceState = "Conflict"
	// StateError: a API recusou alguma policy; nada foi alterado no namespace.
	StateError NamespaceState = "Error"
)

// NamespaceStatus é o resultado em um namespace.
type NamespaceStatus struct {
	Name  string         `json:"name"`
	State NamespaceState `json:"state"`
	// +optional
	Message string `json:"message,omitempty"`
}

// NetworkPolicyProfileStatus é o estado observado.
type NetworkPolicyProfileStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// Quantos namespaces existentes o perfil escolhe.
	// +optional
	MatchedNamespaces int32 `json:"matchedNamespaces"`
	// Em quantos deles as policies estão em dia.
	// +optional
	AppliedNamespaces int32 `json:"appliedNamespaces"`
	// +listType=map
	// +listMapKey=name
	// +optional
	Namespaces []NamespaceStatus `json:"namespaces,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=npp
// +kubebuilder:printcolumn:name="Modo",type=string,JSONPath=`.spec.mode`
// +kubebuilder:printcolumn:name="Namespaces",type=integer,JSONPath=`.status.matchedNamespaces`
// +kubebuilder:printcolumn:name="Aplicados",type=integer,JSONPath=`.status.appliedNamespaces`
// +kubebuilder:printcolumn:name="Pronto",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Idade",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 63",message="o nome do perfil deve ter no máximo 63 caracteres"

// NetworkPolicyProfile é um conjunto de NetworkPolicies aplicado aos namespaces que ele escolhe.
type NetworkPolicyProfile struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   NetworkPolicyProfileSpec   `json:"spec"`
	Status NetworkPolicyProfileStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// NetworkPolicyProfileList contém uma lista de NetworkPolicyProfile.
type NetworkPolicyProfileList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []NetworkPolicyProfile `json:"items"`
}

func init() {
	SchemeBuilder.Register(&NetworkPolicyProfile{}, &NetworkPolicyProfileList{})
}
