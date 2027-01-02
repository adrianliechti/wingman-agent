package provider

import (
	"cmp"
	"os"
	"strings"
)

// Endpoint keeps the provider used for telemetry together with the client
// settings selected at startup. Variable identifies an environment override.
type Endpoint struct {
	Name     string
	BaseURL  string
	Token    string
	Variable string
}

// FromEnvironment selects the first configured provider in launcher order.
func FromEnvironment() (Endpoint, bool) {
	value := func(name string) string { return strings.TrimSpace(os.Getenv(name)) }
	if value("WINGMAN_URL") != "" {
		root, token := Wingman("", "")
		return Endpoint{Name: "wingman", Variable: "WINGMAN_URL", BaseURL: root + "/v1", Token: token}, true
	}
	if token := value("OPENAI_API_KEY"); token != "" {
		url := cmp.Or(value("OPENAI_BASE_URL"), "https://api.openai.com/v1")
		return Endpoint{Name: "openai", Variable: "OPENAI_API_KEY", BaseURL: url, Token: token}, true
	}
	if token := value("OPENROUTER_API_KEY"); token != "" {
		return Endpoint{Name: "openrouter", Variable: "OPENROUTER_API_KEY", BaseURL: "https://openrouter.ai/api/v1", Token: token}, true
	}
	host, token := value("OLLAMA_HOST"), value("OLLAMA_API_KEY")
	if host == "" && token == "" {
		return Endpoint{}, false
	}
	variable := "OLLAMA_HOST"
	if host == "" {
		variable = "OLLAMA_API_KEY"
		host = "https://ollama.com"
	} else if !strings.Contains(host, "://") {
		host = "http://" + host
	}
	return Endpoint{Name: "ollama", Variable: variable, BaseURL: strings.TrimRight(host, "/") + "/v1", Token: cmp.Or(token, "-")}, true
}
