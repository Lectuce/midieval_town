package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"cybertown/internal/agent/engine"
)

// Models are capability assignments, not a keyword classifier. Ordinary chat
// keeps its tool permissions; only authoritative validation controls actions.
func GameEngineConfig(tasks []string, maxTokens int64, maxRounds int, timeout time.Duration) (engine.Config, error) {
	keys := map[string]string{"npc": "NPC_CHAT", "negotiation_invitation": "NPC_INVITATION", "negotiation_discussion": "NPC_DISCUSSION", "director": "DIRECTOR"}
	c := engine.Config{Model: strings.TrimSpace(os.Getenv("MODEL")), MaxTokens: maxTokens, MaxRounds: maxRounds, TurnTimeout: timeout,
		AttemptTimeout: 8 * time.Second, MaxModelRetries: 1, MaxModelCalls: maxRounds + 2,
		CircuitFailures: 3, CircuitCooldown: 30 * time.Second, EnablePromptCache: true, Routes: map[string]engine.ModelRoute{}}
	if raw := strings.TrimSpace(os.Getenv("PROMPT_CACHE_CONTROL")); strings.EqualFold(raw, "false") || raw == "0" {
		c.EnablePromptCache = false
	}
	if raw := strings.TrimSpace(os.Getenv("MODEL_ATTEMPT_TIMEOUT")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < time.Second || d > 20*time.Second {
			return c, fmt.Errorf("MODEL_ATTEMPT_TIMEOUT must be between 1s and 20s")
		}
		c.AttemptTimeout = d
	}
	for _, task := range tasks {
		prefix, ok := keys[task]
		if !ok {
			return c, fmt.Errorf("unknown model task %s", task)
		}
		model := strings.TrimSpace(os.Getenv(prefix + "_MODEL"))
		if model == "" {
			model = c.Model
		}
		fallback := strings.TrimSpace(os.Getenv(prefix + "_FALLBACK_MODEL"))
		if fallback == "" {
			fallback = strings.TrimSpace(os.Getenv("FALLBACK_MODEL"))
		}
		if model == "" {
			return c, fmt.Errorf("set %s_MODEL or MODEL", prefix)
		}
		c.Routes[task] = engine.ModelRoute{Model: model, Fallback: fallback}
	}
	if c.Model == "" && len(tasks) > 0 {
		c.Model = c.Routes[tasks[0]].Model
	}
	return c, nil
}
