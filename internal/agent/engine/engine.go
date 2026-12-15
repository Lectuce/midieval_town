package engine

import (
	"fmt"
	"sync"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
)

type ProviderCapabilities struct {
	SupportsExplicitCache    bool
	SupportsForcedToolChoice bool
	SupportsOutputSchema     bool
	DisableThinking          bool
}

type Config struct {
	Model              string
	MaxTokens          int64
	MaxRounds          int
	MaxModelRetries    int
	MaxContinuations   int
	RetryBaseDelay     time.Duration
	TurnTimeout        time.Duration
	FallbackModel      string
	Routes             map[string]ModelRoute
	AttemptTimeout     time.Duration
	MaxModelCalls      int
	CircuitFailures    int
	CircuitCooldown    time.Duration
	EnablePromptCache  bool
	ArkSessionAffinity bool
	// Isolate independent evaluation worlds that reuse the same fixture IDs.
	CacheSessionNamespace string
	DefaultCapabilities   ProviderCapabilities

	RepairPrefix *ArkRepairPrefix
	// The evaluator meters each physical create/reuse separately within its global cap.
	ObserveRepairRequest func(string, anthropic.MessageNewParams, func() (*anthropic.Message, error)) (*anthropic.Message, error)
}

type ModelRoute struct {
	UseArkPrefix         bool
	Model                string
	Fallback             string
	Capabilities         *ProviderCapabilities
	FallbackCapabilities *ProviderCapabilities
}

type rejectedCapabilities struct {
	explicitCache    bool
	forcedToolChoice bool
	outputSchema     bool
	disableThinking  bool
}

type Engine struct {
	model           Model
	config          Config
	toolDefinitions map[string][]anthropic.ToolUnionParam
	toolHandlers    map[string]map[string]ToolHandler
	breakerMu       sync.Mutex
	breakers        map[string]breakerState
	rejectedCaps    map[string]rejectedCapabilities
}

func New(model Model,
	config Config,
	toolDefinitions map[string][]anthropic.ToolUnionParam,
	toolHandlers map[string]map[string]ToolHandler,
) (*Engine, error) {

	if model == nil {
		return nil, fmt.Errorf("model is required")
	}
	if config.Model == "" {
		return nil, fmt.Errorf("model name is required")
	}
	if config.MaxTokens <= 0 {
		return nil, fmt.Errorf("max tokens must be positive")
	}
	if config.MaxRounds <= 0 {
		return nil, fmt.Errorf("max rounds must be positive")
	}
	if config.TurnTimeout < 0 {
		return nil, fmt.Errorf("turn timeout cannot be negative")
	}
	if config.MaxModelRetries < 0 || config.MaxModelRetries > 2 || config.MaxModelCalls < 0 || config.MaxModelCalls > 16 || config.AttemptTimeout < 0 || config.RetryBaseDelay < 0 || config.CircuitFailures < 0 || config.CircuitCooldown < 0 {
		return nil, fmt.Errorf("invalid model reliability limits")
	}
	if config.MaxModelCalls == 0 {
		config.MaxModelCalls = config.MaxRounds + 2
	}
	if config.RetryBaseDelay == 0 {
		config.RetryBaseDelay = 200 * time.Millisecond
	}
	if config.CircuitFailures == 0 {
		config.CircuitFailures = 3
	}
	if config.CircuitCooldown == 0 {
		config.CircuitCooldown = 30 * time.Second
	}
	for set, r := range config.Routes {
		if r.Model == "" {
			return nil, fmt.Errorf("model required for route %s", set)
		}
	}

	err := validateTools(toolDefinitions, toolHandlers)
	if err != nil {
		return nil, err
	}

	return &Engine{
		model:           model,
		config:          config,
		toolDefinitions: toolDefinitions,
		toolHandlers:    toolHandlers,
		breakers:        make(map[string]breakerState),
		rejectedCaps:    make(map[string]rejectedCapabilities),
	}, nil

}

func validateTools(
	definitions map[string][]anthropic.ToolUnionParam,
	handlers map[string]map[string]ToolHandler,
) error {

	for setName, toolDefinitions := range definitions {

		setHandlers, ok := handlers[setName]
		if !ok {
			return fmt.Errorf("tool handlers not found for set: %v", setName)
		}

		names := make(map[string]struct{}, 0)

		for _, definition := range toolDefinitions {

			if definition.OfTool == nil {
				continue
			}

			name := string(definition.OfTool.Name)

			if name == "" {
				return fmt.Errorf("tool name is empty in set: %v", setName)
			}

			_, ok := names[name]
			if ok {
				return fmt.Errorf("duplicate tool %v in set %v", name, setName)
			}

			names[name] = struct{}{}

			handler, ok := setHandlers[name]
			if !ok {
				return fmt.Errorf("handler not found for tool %v in set %v", name, setName)
			}

			if handler == nil {
				return fmt.Errorf("handler is nil for tool %v in set %v", name, setName)
			}

		}

		for name := range setHandlers {

			_, ok := names[name]
			if !ok {
				return fmt.Errorf("definition not found for handler %v in set %v", name, setName)
			}

		}

	}

	for setName := range handlers {
		_, ok := definitions[setName]
		if !ok {
			return fmt.Errorf("tool definitions not found for set: %s", setName)
		}
	}

	return nil
}
