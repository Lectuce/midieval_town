package config

import "testing"

func TestGameModelTierDefaultsAndOverrides(t *testing.T) {
	t.Setenv("MODEL", "baseline")
	t.Setenv("FALLBACK_MODEL", "backup")
	t.Setenv("NPC_CHAT_MODEL", "fast")
	t.Setenv("NPC_CHAT_FALLBACK_MODEL", "")
	t.Setenv("DIRECTOR_MODEL", "reasoner")
	t.Setenv("DIRECTOR_FALLBACK_MODEL", "reasoner-backup")
	c, err := GameEngineConfig([]string{"npc", "director"}, 100, 1, 0)
	if err != nil || c.EnablePromptCache || !c.DefaultCapabilities.SupportsForcedToolChoice || c.Routes["npc"].Model != "fast" || c.Routes["npc"].Fallback != "backup" || c.Routes["director"].Model != "reasoner" || c.Routes["director"].Fallback != "reasoner-backup" {
		t.Fatal(c, err)
	}
	t.Setenv("PROMPT_CACHE_CONTROL", "true")
	c, err = GameEngineConfig([]string{"npc"}, 100, 1, 0)
	if err != nil || !c.EnablePromptCache || !c.Routes["npc"].Capabilities.SupportsExplicitCache {
		t.Fatal("expected PROMPT_CACHE_CONTROL=true to enable prompt cache", c, err)
	}
	t.Setenv("PROMPT_CACHE_CONTROL", "false")
	t.Setenv("NPC_CHAT_MODEL", "claude-3-5-sonnet")
	c, err = GameEngineConfig([]string{"npc"}, 100, 1, 0)
	if err != nil || c.EnablePromptCache {
		t.Fatal("expected PROMPT_CACHE_CONTROL=false to override claude cache default", c, err)
	}
	t.Setenv("PROMPT_CACHE_CONTROL", "")
	c, err = GameEngineConfig([]string{"npc"}, 100, 1, 0)
	if err != nil || !c.Routes["npc"].Capabilities.SupportsExplicitCache {
		t.Fatal("expected claude model to enable explicit cache by default", c, err)
	}
	t.Setenv("MODEL", "")
	t.Setenv("NPC_CHAT_MODEL", "")
	if _, err := GameEngineConfig([]string{"npc"}, 100, 1, 0); err == nil {
		t.Fatal("empty model configuration accepted")
	}
}
