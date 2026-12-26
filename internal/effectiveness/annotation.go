package effectiveness

import (
	"encoding/json"
	"slices"
)

// Annotation liga o log de ACLs do OVN-Kubernetes em um namespace.
const Annotation = "k8s.ovn.org/acl-logging"

const (
	denyLevel  = "alert"
	allowLevel = "notice"
)

// Logging é o que o OVN registra de um namespace.
type Logging struct {
	// Enabled registra as conexões bloqueadas.
	Enabled bool `json:"enabled"`
	// Allowed registra também as liberadas.
	Allowed bool `json:"allowed"`
	// Invalid indica uma anotação que o OVN ignora.
	Invalid bool `json:"invalid,omitempty"`
}

// LoggingOf interpreta a anotação com as mesmas regras do OVN-Kubernetes.
func LoggingOf(annotations map[string]string) Logging {
	raw := annotations[Annotation]
	if raw == "" {
		return Logging{}
	}
	var levels struct{ Allow, Deny string }
	if err := json.Unmarshal([]byte(raw), &levels); err != nil {
		return Logging{Invalid: true}
	}
	valid := func(l string) bool {
		return slices.Contains([]string{"alert", "warning", "notice", "info", "debug"}, l)
	}
	l := Logging{Enabled: valid(levels.Deny), Allowed: valid(levels.Allow)}
	l.Invalid = levels.Deny != "" && !l.Enabled || levels.Allow != "" && !l.Allowed
	return l
}

// Value é o texto da anotação.
func (l Logging) Value() string {
	levels := map[string]string{"deny": denyLevel}
	if l.Allowed {
		levels["allow"] = allowLevel
	}
	raw, _ := json.Marshal(levels) // um mapa de textos sempre vira JSON
	return string(raw)
}
