package config

import (
	"testing"
	"time"
)

func TestGameModelTierDefaultsAndOverrides(t *testing.T) {
	t.Setenv("PROMPT_CACHE_CONTROL", "")
	t.Setenv("STRUCTURED_TOOL_CHOICE", "")
	t.Setenv("STRUCTURED_OUTPUT_SCHEMA", "")
	t.Setenv("MODEL_ATTEMPT_TIMEOUT", "")
	t.Setenv("MODEL", "baseline")
	t.Setenv("FALLBACK_MODEL", "backup")
	t.Setenv("NPC_CHAT_MODEL", "fast")
	t.Setenv("NPC_CHAT_FALLBACK_MODEL", "")
	t.Setenv("DIRECTOR_MODEL", "reasoner")
	t.Setenv("DIRECTOR_FALLBACK_MODEL", "reasoner-backup")
	c, err := GameEngineConfig([]string{"npc", "director"}, 100, 1, 0)
	if err != nil || c.EnablePromptCache || c.DefaultCapabilities.SupportsForcedToolChoice || c.Routes["npc"].Model != "fast" || c.Routes["npc"].Fallback != "backup" || c.Routes["director"].Model != "reasoner" || c.Routes["director"].Fallback != "reasoner-backup" {
		t.Fatal(c, err)
	}
	t.Setenv("STRUCTURED_TOOL_CHOICE", "true")
	c, err = GameEngineConfig([]string{"npc"}, 100, 1, 0)
	if err != nil || !c.DefaultCapabilities.SupportsForcedToolChoice || !c.Routes["npc"].Capabilities.SupportsForcedToolChoice {
		t.Fatal("expected STRUCTURED_TOOL_CHOICE=true to enable forced tool choice", c, err)
	}
	t.Setenv("STRUCTURED_TOOL_CHOICE", "")
	t.Setenv("PROMPT_CACHE_CONTROL", "true")
	c, err = GameEngineConfig([]string{"npc"}, 100, 1, 0)
	if err != nil || !c.EnablePromptCache || !c.Routes["npc"].Capabilities.SupportsExplicitCache {
		t.Fatal("expected PROMPT_CACHE_CONTROL=true to enable prompt cache", c, err)
	}
	t.Setenv("PROMPT_CACHE_CONTROL", "false")
	t.Setenv("STRUCTURED_TOOL_CHOICE", "false")
	t.Setenv("NPC_CHAT_MODEL", "claude-3-5-sonnet")
	c, err = GameEngineConfig([]string{"npc"}, 100, 1, 0)
	if err != nil || c.EnablePromptCache || c.Routes["npc"].Capabilities.SupportsForcedToolChoice {
		t.Fatal("expected explicit env overrides to disable claude cache and tool choice defaults", c, err)
	}
	t.Setenv("PROMPT_CACHE_CONTROL", "")
	t.Setenv("STRUCTURED_TOOL_CHOICE", "")
	c, err = GameEngineConfig([]string{"npc"}, 100, 1, 0)
	if err != nil || !c.Routes["npc"].Capabilities.SupportsExplicitCache || !c.Routes["npc"].Capabilities.SupportsForcedToolChoice {
		t.Fatal("expected claude model to enable explicit cache and forced tool choice by default", c, err)
	}
	t.Setenv("MODEL", "")
	t.Setenv("NPC_CHAT_MODEL", "")
	if _, err := GameEngineConfig([]string{"npc"}, 100, 1, 0); err == nil {
		t.Fatal("empty model configuration accepted")
	}
}

func TestTimeoutAndEnvMaxTokensBounds(t *testing.T) {
	t.Setenv("MODEL", "baseline")
	t.Setenv("MODEL_ATTEMPT_TIMEOUT", "60s")
	c, err := GameEngineConfig([]string{"director"}, 1024, 1, 30*time.Second)
	if err != nil || c.AttemptTimeout != 60*time.Second || c.TurnTimeout != 60*time.Second {
		t.Fatalf("expected 60s attempt and turn timeout, got attempt=%v turn=%v err=%v", c.AttemptTimeout, c.TurnTimeout, err)
	}
	t.Setenv("MODEL_ATTEMPT_TIMEOUT", "61s")
	if _, err := GameEngineConfig([]string{"director"}, 1024, 1, 30*time.Second); err == nil {
		t.Fatal("expected MODEL_ATTEMPT_TIMEOUT=61s to be rejected")
	}

	t.Setenv("DISCUSSION_MAX_TOKENS", "")
	v, err := EnvMaxTokens("DISCUSSION_MAX_TOKENS", 1024)
	if err != nil || v != 1024 {
		t.Fatalf("expected default 1024, got %d err=%v", v, err)
	}
	t.Setenv("DISCUSSION_MAX_TOKENS", "2048")
	v, err = EnvMaxTokens("DISCUSSION_MAX_TOKENS", 1024)
	if err != nil || v != 2048 {
		t.Fatalf("expected 2048, got %d err=%v", v, err)
	}
	for _, bad := range []string{"abc", "100", "99999"} {
		t.Setenv("DISCUSSION_MAX_TOKENS", bad)
		if _, err := EnvMaxTokens("DISCUSSION_MAX_TOKENS", 1024); err == nil {
			t.Fatalf("expected invalid token cap %q to fail", bad)
		}
	}

	t.Setenv("MODEL_ATTEMPT_TIMEOUT", "")
	t.Setenv("DISABLE_THINKING", "true")
	t.Setenv("DIRECTOR_DISABLE_THINKING", "")
	t.Setenv("NPC_CHAT_DISABLE_THINKING", "false")
	c, err = GameEngineConfig([]string{"npc", "director"}, 1024, 1, 0)
	if err != nil || !c.Routes["director"].Capabilities.DisableThinking || c.Routes["npc"].Capabilities.DisableThinking {
		t.Fatalf("unexpected DisableThinking overrides: %+v err=%v", c.Routes, err)
	}
}
