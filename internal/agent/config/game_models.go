package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"cybertown/internal/agent/engine"
)

func RepairPrefixFromEnv() (*engine.ArkRepairPrefix, error) {
	endpoint := strings.TrimSpace(os.Getenv("ARK_REPAIR_RESPONSES_URL"))
	if endpoint == "" {
		for _, k := range []string{"ARK_REPAIR_PREFIX_MODEL", "ARK_TRANSPORT_DIRECTOR_PREFIX_MODEL", "ARK_TRANSPORT_PAYER_PREFIX_MODEL"} {
			if strings.TrimSpace(os.Getenv(k)) != "" {
				return nil, fmt.Errorf("%s requires ARK_REPAIR_RESPONSES_URL", k)
			}
		}
	}
	key := os.Getenv("ARK_RESPONSES_API_KEY")
	if key == "" {
		key = API_KEY
	}
	return engine.NewArkRepairPrefix(endpoint, key)
}

// ConfigureArkPrefix keeps the versioned Responses model separate from the
// Messages route used on fallback. Only these single-step JSON turns opt in.
func ConfigureArkPrefix(c *engine.Config, cache *engine.ArkRepairPrefix) {
	c.RepairPrefix = cache
	if cache == nil {
		return
	}
	for _, spec := range []struct{ task, name, modelEnv string }{
		{"negotiation_discussion", "repair_discussion", "ARK_REPAIR_PREFIX_MODEL"},
		{"negotiation_discussion", "transport_payer", "ARK_TRANSPORT_PAYER_PREFIX_MODEL"},
		{"director", "transport_director", "ARK_TRANSPORT_DIRECTOR_PREFIX_MODEL"},
	} {
		base, ok := c.Routes[spec.task]
		model := strings.TrimSpace(os.Getenv(spec.modelEnv))
		if !ok || model == "" {
			continue
		}
		fallback := base
		if current, ok := c.Routes[spec.name]; ok {
			fallback = current
		}
		c.Routes[spec.name] = engine.ModelRoute{
			Model: model, UseArkPrefix: true,
			Capabilities: &engine.ProviderCapabilities{DisableThinking: base.Capabilities.DisableThinking},
			Fallback:     fallback.Model, FallbackCapabilities: fallback.Capabilities,
		}
	}
}

// EnvMaxTokens reads a positive per-task output token cap from the environment.
func EnvMaxTokens(key string, fallback int64) (int64, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 256 || v > 16384 {
		return 0, fmt.Errorf("%s must be between 256 and 16384", key)
	}
	return v, nil
}

func applyBoolEnv(key string, dst *bool) {
	raw := strings.TrimSpace(os.Getenv(key))
	if strings.EqualFold(raw, "true") || raw == "1" {
		*dst = true
	} else if strings.EqualFold(raw, "false") || raw == "0" {
		*dst = false
	}
}

func capabilitiesForModel(model string) engine.ProviderCapabilities {
	isClaude := strings.Contains(strings.ToLower(model), "claude")
	cap := engine.ProviderCapabilities{
		SupportsExplicitCache:    isClaude,
		SupportsForcedToolChoice: isClaude,
		SupportsOutputSchema:     false,
	}
	applyBoolEnv("PROMPT_CACHE_CONTROL", &cap.SupportsExplicitCache)
	applyBoolEnv("STRUCTURED_TOOL_CHOICE", &cap.SupportsForcedToolChoice)
	applyBoolEnv("STRUCTURED_OUTPUT_SCHEMA", &cap.SupportsOutputSchema)
	applyBoolEnv("DISABLE_THINKING", &cap.DisableThinking)
	return cap
}

// Models are capability assignments, not a keyword classifier. Ordinary chat
// keeps its tool permissions; only authoritative validation controls actions.
func GameEngineConfig(tasks []string, maxTokens int64, maxRounds int, timeout time.Duration) (engine.Config, error) {
	keys := map[string]string{"npc": "NPC_CHAT", "negotiation_invitation": "NPC_INVITATION", "negotiation_discussion": "NPC_DISCUSSION", "director": "DIRECTOR"}
	model := strings.TrimSpace(os.Getenv("MODEL"))
	c := engine.Config{Model: model, MaxTokens: maxTokens, MaxRounds: maxRounds, TurnTimeout: timeout,
		AttemptTimeout: 8 * time.Second, MaxModelRetries: 1, MaxModelCalls: maxRounds + 2,
		CircuitFailures: 3, CircuitCooldown: 30 * time.Second, DefaultCapabilities: capabilitiesForModel(model),
		Routes: map[string]engine.ModelRoute{}}
	c.EnablePromptCache = c.DefaultCapabilities.SupportsExplicitCache
	// Opt-in for the configured Ark Messages endpoint (including forwarding proxies).
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ARK_SESSION_AFFINITY"))) {
	case "true", "1":
		c.ArkSessionAffinity = true
	case "", "false", "0":
	default:
		return c, fmt.Errorf("ARK_SESSION_AFFINITY must be true or false")
	}
	if raw := strings.TrimSpace(os.Getenv("MODEL_ATTEMPT_TIMEOUT")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < time.Second || d > 60*time.Second {
			return c, fmt.Errorf("MODEL_ATTEMPT_TIMEOUT must be between 1s and 60s")
		}
		c.AttemptTimeout = d
		if c.TurnTimeout > 0 && c.AttemptTimeout > c.TurnTimeout {
			c.TurnTimeout = c.AttemptTimeout
		}
	}
	for _, task := range tasks {
		prefix, ok := keys[task]
		if !ok {
			return c, fmt.Errorf("unknown model task %s", task)
		}
		taskModel := strings.TrimSpace(os.Getenv(prefix + "_MODEL"))
		if taskModel == "" {
			taskModel = c.Model
		}
		fallback := strings.TrimSpace(os.Getenv(prefix + "_FALLBACK_MODEL"))
		if fallback == "" {
			fallback = strings.TrimSpace(os.Getenv("FALLBACK_MODEL"))
		}
		if taskModel == "" {
			return c, fmt.Errorf("set %s_MODEL or MODEL", prefix)
		}
		primCap := capabilitiesForModel(taskModel)
		applyBoolEnv(prefix+"_DISABLE_THINKING", &primCap.DisableThinking)
		fbCap := capabilitiesForModel(fallback)
		applyBoolEnv(prefix+"_DISABLE_THINKING", &fbCap.DisableThinking)
		c.Routes[task] = engine.ModelRoute{
			Model:                taskModel,
			Fallback:             fallback,
			Capabilities:         &primCap,
			FallbackCapabilities: &fbCap,
		}
		var routeName, envPrefix string
		switch task {
		case "npc":
			routeName, envPrefix = "npc_light", "NPC_LIGHT"
		case "director":
			routeName, envPrefix = "transport_director", "TRANSPORT_DIRECTOR"
		case "negotiation_discussion":
			routeName, envPrefix = "transport_carrier", "TRANSPORT_CARRIER"
		default:
			continue
		}
		if override := strings.TrimSpace(os.Getenv(envPrefix + "_MODEL")); override != "" {
			route := c.Routes[task]
			if route.Fallback == "" && override != taskModel {
				route.Fallback, route.FallbackCapabilities = taskModel, route.Capabilities
			}
			cap := capabilitiesForModel(override)
			applyBoolEnv(envPrefix+"_DISABLE_THINKING", &cap.DisableThinking)
			route.Model, route.Capabilities = override, &cap
			c.Routes[routeName] = route
		}
	}
	if c.Model == "" && len(tasks) > 0 {
		c.Model = c.Routes[tasks[0]].Model
		c.DefaultCapabilities = *c.Routes[tasks[0]].Capabilities
		c.EnablePromptCache = c.DefaultCapabilities.SupportsExplicitCache
	}
	return c, nil
}
