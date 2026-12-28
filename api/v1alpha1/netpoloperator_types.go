/*
Licensed under the Apache License, Version 2.0 (the "License").
*/

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// NetPolOperatorSpec são as opções da instalação pelo OLM. O console do OpenShift as mostra em um
// formulário, com os textos de config/manifests/bases. Os campos ficam no primeiro nível porque o
// formulário recolhe os aninhados.
type NetPolOperatorSpec struct {
	// Só administradores criam, alteram ou apagam NetworkPolicies no cluster.
	// +kubebuilder:default=true
	// +optional
	NetworkPolicyGuard bool `json:"networkPolicyGuard"`

	// O operador só se conecta ao DNS, à API do cluster e ao login do OpenShift, pelas portas padrão.
	// +kubebuilder:default=true
	// +optional
	RestrictEgress bool `json:"restrictEgress"`

	// Interface web, com o login do OpenShift.
	// +kubebuilder:default=true
	// +optional
	WebInterface bool `json:"webInterface"`

	// Guarda a auditoria, as coletas de tráfego e a primeira medição do painel em um volume.
	// +kubebuilder:default=true
	// +optional
	Storage bool `json:"storage"`

	// Tamanho do volume. Pode aumentar depois, se a StorageClass permitir; não diminui.
	// É texto, e não Quantity, porque o formulário do console não mostra campos com anyOf.
	// +kubebuilder:default="5Gi"
	// +kubebuilder:validation:MaxLength=16
	// +kubebuilder:validation:Pattern=`^[1-9][0-9]*(Mi|Gi|Ti)$`
	// +optional
	StorageSize string `json:"storageSize,omitempty"`

	// StorageClass do volume. Vazio usa a padrão do cluster. Só vale ao criar o volume.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	StorageClassName string `json:"storageClassName,omitempty"`

	// Registra na auditoria quem fez cada alteração por oc ou pelo console.
	// +kubebuilder:default=true
	// +optional
	AuditWebhook bool `json:"auditWebhook"`

	// Dias que a auditoria fica no volume. 0 guarda para sempre.
	// +kubebuilder:default=365
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=36500
	// +optional
	AuditRetentionDays int32 `json:"auditRetentionDays"`

	// Testes das policies com conexões reais. Dá ao operador a permissão de criar pods de teste.
	// +kubebuilder:default=true
	// +optional
	PolicyTests bool `json:"policyTests"`

	// Painel de efetividade e monitoramento de bloqueios. Exige OVN-Kubernetes.
	// +kubebuilder:default=true
	// +optional
	EffectivenessPanel bool `json:"effectivenessPanel"`

	// Descoberta de tráfego. Exige o operador Network Observability, instalado à parte.
	// +kubebuilder:default=false
	// +optional
	TrafficDiscovery bool `json:"trafficDiscovery"`

	// Namespace do FlowCollector, o único que pode enviar tráfego à descoberta.
	// +kubebuilder:default=netobserv
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +optional
	FlowCollectorNamespace string `json:"flowCollectorNamespace,omitempty"`

	// Imagem do oauth-proxy, para clusters sem acesso a registry.redhat.io. Vazio usa a do pacote.
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9][A-Za-z0-9._:/@-]*$`
	// +optional
	OAuthProxyImage string `json:"oauthProxyImage,omitempty"`

	// CPU e memória do operador. Vazio usa os valores do pacote.
	// +optional
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`

	// Logs em texto e mais detalhados, no lugar de JSON.
	// +kubebuilder:default=false
	// +optional
	DebugLogs bool `json:"debugLogs"`
}

const (
	// NetPolOperatorName é o único nome aceito, porque só cabe uma instalação por cluster.
	NetPolOperatorName = "cluster"

	// ConditionAvailable indica se o operador está no ar com as opções pedidas.
	ConditionAvailable = "Available"
	// ConditionTrafficSource indica se há de onde receber o tráfego da descoberta.
	ConditionTrafficSource = "TrafficSource"
)

// NetPolOperatorStatus é a situação da instalação.
type NetPolOperatorStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// Endereço da interface web.
	// +optional
	URL string `json:"url,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:validation:XValidation:rule="self.metadata.name == 'cluster'",message="o nome precisa ser cluster: só cabe uma instalação por cluster"
// +kubebuilder:printcolumn:name="Disponível",type=string,JSONPath=`.status.conditions[?(@.type=="Available")].status`
// +kubebuilder:printcolumn:name="Interface",type=string,JSONPath=`.status.url`
// +kubebuilder:printcolumn:name="Idade",type=date,JSONPath=`.metadata.creationTimestamp`

// NetPolOperator instala o operador com as opções escolhidas. Só existe na instalação pelo OLM.
type NetPolOperator struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +kubebuilder:default={}
	// +optional
	Spec NetPolOperatorSpec `json:"spec,omitempty"`
	// +optional
	Status NetPolOperatorStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// NetPolOperatorList é uma lista de instalações.
type NetPolOperatorList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []NetPolOperator `json:"items"`
}

func init() {
	SchemeBuilder.Register(&NetPolOperator{}, &NetPolOperatorList{})
}
