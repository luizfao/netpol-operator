/*
Licensed under the Apache License, Version 2.0 (the "License").
*/

package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// TestDestination é um destino escolhido por quem pede o teste.
type TestDestination struct {
	// IP ou nome, por exemplo registry.redhat.io ou redis.banco.svc.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-zA-Z0-9]([-a-zA-Z0-9.]*[a-zA-Z0-9])?$`
	Host string `json:"host"`

	// Porta TCP.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port"`
}

// NetworkPolicyTestSpec descreve o teste. O namespace testado é o do próprio objeto.
type NetworkPolicyTestSpec struct {
	// Labels dos pods de teste, para exercitar policies que escolhem pods por label.
	// Os pods de teste nunca ficam prontos, então não entram nos Services da aplicação.
	// +kubebuilder:validation:MaxProperties=20
	// +optional
	PodLabels map[string]string `json:"podLabels,omitempty"`

	// Destinos de saída testados além dos padrões.
	// +kubebuilder:validation:MaxItems=20
	// +listType=atomic
	// +optional
	Destinations []TestDestination `json:"destinations,omitempty"`

	// Liga (true) ou desliga (false) o monitoramento de bloqueios do namespace durante o teste.
	// No fim, ele volta a como estava. Sem este campo, o teste não mexe no monitoramento.
	// +optional
	Monitoring *bool `json:"monitoring,omitempty"`
}

// MonitoringState é a etapa da troca do monitoramento.
type MonitoringState string

const (
	// MonitoringPending indica que o valor anterior foi guardado e a troca ainda vai ocorrer.
	MonitoringPending MonitoringState = "Pending"
	// MonitoringActive indica que vale o que o teste pediu.
	MonitoringActive MonitoringState = "Active"
	// MonitoringRestored indica que o teste não controla mais o monitoramento.
	MonitoringRestored MonitoringState = "Restored"
)

// TestMonitoring guarda o que é preciso para desfazer a troca, mesmo depois de um reinício do operador.
type TestMonitoring struct {
	State MonitoringState `json:"state"`
	// Valor da anotação do OVN antes do teste. Vazio quando ela não existia.
	// +optional
	Previous string `json:"previous,omitempty"`
	// Valor durante o teste. Vazio quando o teste a retira.
	// +optional
	Applied string `json:"applied,omitempty"`
}

// TestPhase é a etapa do teste.
type TestPhase string

const (
	// TestRunning indica que os pods estão sendo criados ou testando.
	TestRunning TestPhase = "Running"
	// TestCompleted indica que há resultado, com ou sem divergências.
	TestCompleted TestPhase = "Completed"
	// TestError indica que não foi possível testar.
	TestError TestPhase = "Error"
)

// Access diz se uma conexão passa.
type Access string

const (
	// AccessAllowed: a conexão chega ao destino, mesmo que ele a recuse.
	AccessAllowed Access = "Allowed"
	// AccessBlocked: não houve resposta.
	AccessBlocked Access = "Blocked"
)

// TestResult compara o que as policies definem com o que aconteceu.
type TestResult string

const (
	// ResultPass indica que o tráfego seguiu as policies.
	ResultPass TestResult = "Pass"
	// ResultFail indica que o tráfego contrariou as policies.
	ResultFail TestResult = "Fail"
	// ResultInconclusive indica que não dá para atribuir o resultado às policies.
	ResultInconclusive TestResult = "Inconclusive"
)

// TestCheck é uma conexão testada.
type TestCheck struct {
	// Egress sai do namespace; Ingress entra nele.
	Direction string `json:"direction"`
	// Origem: o próprio namespace ou o de controle, onde o operador roda.
	Source      string `json:"source"`
	Description string `json:"description"`
	Protocol    string `json:"protocol"`
	Address     string `json:"address"`
	// O que as NetworkPolicies em vigor definem. Vazio quando não dá para calcular.
	// +optional
	Expected Access `json:"expected,omitempty"`
	// Policies que levaram a Expected.
	// +optional
	Reason string `json:"reason,omitempty"`
	// O que aconteceu na conexão de verdade.
	// +optional
	Actual Access `json:"actual,omitempty"`
	// A mesma conexão a partir do namespace de controle, só para saída.
	// +optional
	Control Access `json:"control,omitempty"`
	// +optional
	Result TestResult `json:"result,omitempty"`
	// +optional
	Message string `json:"message,omitempty"`
}

// NetworkPolicyTestStatus é o resultado.
type NetworkPolicyTestStatus struct {
	// +optional
	Phase TestPhase `json:"phase,omitempty"`
	// +optional
	Message string `json:"message,omitempty"`
	// +optional
	StartTime *metav1.Time `json:"startTime,omitempty"`
	// +optional
	CompletionTime *metav1.Time `json:"completionTime,omitempty"`
	// +optional
	Passed int32 `json:"passed,omitempty"`
	// +optional
	Failed int32 `json:"failed,omitempty"`
	// +optional
	Inconclusive int32 `json:"inconclusive,omitempty"`
	// +optional
	Monitoring *TestMonitoring `json:"monitoring,omitempty"`
	// +listType=atomic
	// +optional
	Checks []TestCheck `json:"checks,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=npt
// +kubebuilder:printcolumn:name="Situação",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Conformes",type=integer,JSONPath=`.status.passed`
// +kubebuilder:printcolumn:name="Divergentes",type=integer,JSONPath=`.status.failed`
// +kubebuilder:printcolumn:name="Inconclusivos",type=integer,JSONPath=`.status.inconclusive`
// +kubebuilder:printcolumn:name="Idade",type=date,JSONPath=`.metadata.creationTimestamp`

// NetworkPolicyTest testa, com conexões reais, as NetworkPolicies em vigor no namespace.
type NetworkPolicyTest struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="um teste não pode ser alterado; crie outro"
	// +kubebuilder:default={}
	// +optional
	Spec NetworkPolicyTestSpec `json:"spec,omitempty"`
	// +optional
	Status NetworkPolicyTestStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// NetworkPolicyTestList é uma lista de testes.
type NetworkPolicyTestList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []NetworkPolicyTest `json:"items"`
}

func init() {
	SchemeBuilder.Register(&NetworkPolicyTest{}, &NetworkPolicyTestList{})
}
