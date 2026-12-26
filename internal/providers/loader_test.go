package providers

import (
	"slices"
	"testing"
)

func TestLoad(t *testing.T) {
	reg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if reg == nil {
		t.Fatal("Load() returned nil registry")
	}
	if len(reg.Providers) == 0 {
		t.Error("Load() returned empty providers list")
	}

	providerIDs := make(map[string]bool, len(reg.Providers))
	for _, p := range reg.Providers {
		if providerIDs[p.ID] {
			t.Errorf("duplicate provider ID %q", p.ID)
		}
		providerIDs[p.ID] = true
		modelIDs := make(map[string]bool, len(p.Models))
		for _, m := range p.Models {
			if modelIDs[m.ID] {
				t.Errorf("duplicate model ID %q in provider %q", m.ID, p.ID)
			}
			modelIDs[m.ID] = true
			if m.ContextWindow <= 0 {
				t.Errorf("model %s/%s has invalid context_window %d", p.ID, m.ID, m.ContextWindow)
			}
		}
	}

}

func TestRegistry_GetProvider(t *testing.T) {
	reg := &Registry{
		Providers: []Provider{
			{ID: "anthropic", Name: "Anthropic"},
			{ID: "openai", Name: "OpenAI"},
		},
	}

	p, ok := reg.GetProvider("anthropic")
	if !ok {
		t.Error("GetProvider('anthropic') should return true")
	}
	if p.ID != "anthropic" || p.Name != "Anthropic" {
		t.Errorf("GetProvider returned wrong provider: %+v", p)
	}

	_, ok = reg.GetProvider("unknown")
	if ok {
		t.Error("GetProvider('unknown') should return false")
	}
}

func TestRegistry_GetModelContextWindow(t *testing.T) {
	reg := &Registry{
		Providers: []Provider{
			{
				ID: "openai",
				Models: []Model{
					{ID: "gpt-5.4", ContextWindow: 1050000},
				},
			},
		},
	}

	got, ok := reg.GetModelContextWindow("openai", "gpt-5.4")
	if !ok {
		t.Fatal("expected lookup success")
	}
	if got != 1050000 {
		t.Fatalf("expected 1050000, got %d", got)
	}

	if _, ok := reg.GetModelContextWindow("openai", "unknown"); ok {
		t.Fatal("expected unknown model lookup to fail")
	}

	if _, ok := reg.GetModelContextWindow("unknown", "gpt-5.4"); ok {
		t.Fatal("expected unknown provider lookup to fail")
	}
}

func TestCodexMaximumContextWindows(t *testing.T) {
	reg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}

	for modelID, want := range map[string]int{
		"gpt-6.2-astra": 872000,
		"gpt-6.2-sol":   872000,
		"gpt-6.1-sol":   872000,
		"gpt-6.1-terra": 872000,
		"gpt-6-sol":     872000,
		"gpt-6-luna":    872000,
		"gpt-6-astra":   872000,
		"gpt-5.6-luna":  872000,
	} {
		t.Run(modelID, func(t *testing.T) {
			got, ok := reg.GetModelContextWindow("openai-codex", modelID)
			if !ok {
				t.Fatalf("expected to find openai-codex/%s", modelID)
			}
			if got != want {
				t.Errorf("context window = %d, want %d", got, want)
			}
		})
	}
}

func TestMiniMaxM31FlashModels(t *testing.T) {
	reg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	for _, tt := range []struct {
		provider string
		model    string
	}{
		{"minimax", "MiniMax-M3.1-Flash"},
		{"opencode-go", "minimax-m3.1-flash"},
	} {
		t.Run(tt.provider, func(t *testing.T) {
			model, ok := reg.GetModel(tt.provider, tt.model)
			if !ok {
				t.Fatalf("missing model %s/%s", tt.provider, tt.model)
			}
			if model.ContextWindow != 1000000 {
				t.Errorf("context window = %d, want 1000000", model.ContextWindow)
			}
			want := []string{"low", "medium", "high", "xhigh", "max"}
			if !slices.Equal(model.ThinkingEfforts, want) {
				t.Errorf("thinking efforts = %v, want %v", model.ThinkingEfforts, want)
			}
		})
	}
}

func TestModel_ThinkingEffortsLoadFromYAML(t *testing.T) {
	reg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}

	// claude-opus-5 should have thinking efforts
	m, ok := reg.GetModel("anthropic", "claude-opus-5")
	if !ok {
		t.Fatal("expected to find claude-opus-5")
	}
	if !m.SupportsThinkingEffort() {
		t.Error("expected claude-opus-5 to support thinking effort")
	}
	if len(m.ThinkingEfforts) != 5 {
		t.Errorf("expected 5 efforts for claude-opus-5, got %d: %v", len(m.ThinkingEfforts), m.ThinkingEfforts)
	}
	for _, effort := range m.ThinkingEfforts {
		if effort == "off" {
			t.Errorf("did not expect anthropic off effort, got %v", m.ThinkingEfforts)
		}
	}

	// claude-haiku-4-5 should NOT have thinking efforts
	haiku, ok := reg.GetModel("anthropic", "claude-haiku-4-5")
	if !ok {
		t.Fatal("expected to find claude-haiku-4-5")
	}
	if haiku.SupportsThinkingEffort() {
		t.Error("expected claude-haiku-4-5 to NOT support thinking effort")
	}

	// gpt-5.4 should have xhigh
	gpt, ok := reg.GetModel("openai", "gpt-5.4")
	if !ok {
		t.Fatal("expected to find gpt-5.4")
	}
	if !gpt.SupportsThinkingEffort() {
		t.Error("expected gpt-5.4 to support thinking effort")
	}
	foundXHigh := false
	for _, e := range gpt.ThinkingEfforts {
		if e == "xhigh" {
			foundXHigh = true
		}
	}
	if !foundXHigh {
		t.Errorf("expected gpt-5.4 to have xhigh effort, got %v", gpt.ThinkingEfforts)
	}

	codexSol, ok := reg.GetModel("openai-codex", "gpt-6-sol")
	if !ok {
		t.Fatal("expected to find openai-codex/gpt-6-sol")
	}
	if codexSol.ContextWindow != 872000 {
		t.Fatalf("expected openai-codex/gpt-6-sol context 872000, got %d", codexSol.ContextWindow)
	}
	expectedCodexSol := []string{"low", "medium", "high", "xhigh", "max", "ultra"}
	if !slices.Equal(codexSol.ThinkingEfforts, expectedCodexSol) {
		t.Fatalf("expected openai-codex/gpt-6-sol efforts %v, got %v", expectedCodexSol, codexSol.ThinkingEfforts)
	}

	codexLuna, ok := reg.GetModel("openai-codex", "gpt-6-luna")
	if !ok {
		t.Fatal("expected to find openai-codex/gpt-6-luna")
	}
	if codexLuna.ContextWindow != 872000 {
		t.Fatalf("expected openai-codex/gpt-6-luna context 872000, got %d", codexLuna.ContextWindow)
	}
	expectedCodexLuna := []string{"low", "medium", "high", "xhigh", "max"}
	if !slices.Equal(codexLuna.ThinkingEfforts, expectedCodexLuna) {
		t.Fatalf("expected openai-codex/gpt-6-luna efforts %v, got %v", expectedCodexLuna, codexLuna.ThinkingEfforts)
	}

	deepseek, ok := reg.GetModel("deepseek", "deepseek-v4-pro")
	if !ok {
		t.Fatal("expected to find deepseek-v4-pro")
	}
	if !deepseek.SupportsThinkingEffort() {
		t.Error("expected deepseek-v4-pro to support thinking effort")
	}
	expectedDeepSeek := []string{"low", "high", "max"}
	if !slices.Equal(deepseek.ThinkingEfforts, expectedDeepSeek) {
		t.Fatalf("expected deepseek-v4-pro efforts %v, got %v", expectedDeepSeek, deepseek.ThinkingEfforts)
	}

	minimaxProvider, ok := reg.GetProvider("minimax")
	if !ok {
		t.Fatal("expected to find minimax provider")
	}
	if len(minimaxProvider.Models) != 3 {
		t.Fatalf("expected 3 minimax models, got %d", len(minimaxProvider.Models))
	}
	minimaxM4, ok := reg.GetModel("minimax", "MiniMax-M4")
	if !ok {
		t.Fatal("expected to find minimax/MiniMax-M4")
	}
	if minimaxM4.ContextWindow != 1000000 {
		t.Fatalf("expected MiniMax-M4 context 1000000, got %d", minimaxM4.ContextWindow)
	}
	expectedMiniMaxM4 := []string{"low", "medium", "high", "xhigh", "max"}
	if !slices.Equal(minimaxM4.ThinkingEfforts, expectedMiniMaxM4) {
		t.Fatalf("expected MiniMax-M4 efforts %v, got %v", expectedMiniMaxM4, minimaxM4.ThinkingEfforts)
	}

	opencode, ok := reg.GetProvider("opencode-go")
	if !ok {
		t.Fatal("expected to find opencode-go provider")
	}
	if len(opencode.Models) != 34 {
		t.Fatalf("expected 34 opencode-go models, got %d", len(opencode.Models))
	}

	for _, tt := range []struct {
		id      string
		name    string
		context int
		efforts []string
	}{
		{"deepseek-v4.1-flash-fast", "DeepSeek V4.1 Flash 1214 Fast", 1000000, []string{"low", "high", "max"}},
		{"muse-ember-1.1", "Muse Ember 1.1", 1048576, []string{"minimal", "low", "medium", "high", "xhigh", "max"}},
		{"glm-5.3-fast", "GLM-5.3 Fast", 1000000, []string{"low", "high", "max"}},
		{"kimi-k3.1-pro-fast", "Kimi K3.1 Pro Fast", 1048576, []string{"low", "high", "max"}},
		{"kimi-k3.2-flash", "Kimi K3.2 Flash", 1048576, []string{"low", "high", "max"}},
		{"subq-savant-1.4", "SubQ Savant 1.4", 4194304, []string{"low", "high", "max"}},
		{"subq-savant-1.5", "SubQ Savant 1.5", 4194304, []string{"low", "high", "max"}},
	} {
		t.Run(tt.id, func(t *testing.T) {
			model, ok := reg.GetModel("opencode-go", tt.id)
			if !ok {
				t.Fatalf("expected to find opencode-go/%s", tt.id)
			}
			if model.Name != tt.name || model.ContextWindow != tt.context || !slices.Equal(model.ThinkingEfforts, tt.efforts) {
				t.Errorf("unexpected model metadata: %+v", model)
			}
		})
	}

	for _, id := range []string{"hy3", "hy4-preview", "muse-spark-1.2-contributor", "muse-spark-1.3-contributor", "subq-savant-1.4-free"} {
		if _, ok := reg.GetModel("opencode-go", id); ok {
			t.Errorf("expected retired model opencode-go/%s to be absent", id)
		}
	}

	haiku, haikuOK := reg.GetModel("opencode-go", "claude-haiku-5-5")
	if !haikuOK {
		t.Fatal("expected to find opencode-go/claude-haiku-5-5")
	}
	expectedHaiku := []string{"low", "medium", "high", "xhigh", "max"}
	if haiku.Name != "Claude Haiku 5.5" || haiku.ContextWindow != 1000000 || !slices.Equal(haiku.ThinkingEfforts, expectedHaiku) {
		t.Fatalf("unexpected OpenCode Go Haiku metadata: %+v", haiku)
	}
	grok47, ok := reg.GetModel("opencode-go", "grok-4.7")
	if !ok {
		t.Fatal("expected to find opencode-go/grok-4.7")
	}
	if grok47.ContextWindow != 500000 {
		t.Fatalf("expected grok-4.7 context 500000, got %d", grok47.ContextWindow)
	}
	expectedGrok47 := []string{"low", "medium", "high", "xhigh"}
	if !slices.Equal(grok47.ThinkingEfforts, expectedGrok47) {
		t.Fatalf("expected grok-4.7 efforts %v, got %v", expectedGrok47, grok47.ThinkingEfforts)
	}

	gpt6Luna, ok := reg.GetModel("opencode-go", "gpt-6-luna")
	if !ok {
		t.Fatal("expected to find opencode-go/gpt-6-luna")
	}
	if gpt6Luna.ContextWindow != 1050000 {
		t.Fatalf("expected gpt-6-luna context 1050000, got %d", gpt6Luna.ContextWindow)
	}
	expectedGPT6Luna := []string{"none", "low", "medium", "high", "xhigh", "max"}
	if !slices.Equal(gpt6Luna.ThinkingEfforts, expectedGPT6Luna) {
		t.Fatalf("expected gpt-6-luna efforts %v, got %v", expectedGPT6Luna, gpt6Luna.ThinkingEfforts)
	}

	for _, id := range []string{"mimo-v2.6-flash", "mimo-v2.6-pro"} {
		mimo, ok := reg.GetModel("opencode-go", id)
		if !ok {
			t.Fatalf("expected to find opencode-go/%s", id)
		}
		if mimo.ContextWindow != 1048576 {
			t.Fatalf("expected %s context 1048576, got %d", id, mimo.ContextWindow)
		}
		if mimo.SupportsThinkingEffort() {
			t.Fatalf("expected %s to omit thinking efforts, got %v", id, mimo.ThinkingEfforts)
		}
	}

	qwen, ok := reg.GetModel("opencode-go", "qwen3.7-plus")
	if !ok {
		t.Fatal("expected to find opencode-go/qwen3.7-plus")
	}
	if qwen.ContextWindow != 1000000 {
		t.Fatalf("expected qwen3.7-plus context 1000000, got %d", qwen.ContextWindow)
	}
	expectedQwen := []string{"enabled", "disabled"}
	if !slices.Equal(qwen.ThinkingEfforts, expectedQwen) {
		t.Fatalf("expected qwen3.7-plus efforts %v, got %v", expectedQwen, qwen.ThinkingEfforts)
	}

	qwenMax, ok := reg.GetModel("opencode-go", "qwen3.8-max")
	if !ok {
		t.Fatal("expected to find opencode-go/qwen3.8-max")
	}
	if !qwenMax.SupportsThinkingEffort() {
		t.Fatal("expected qwen3.8-max to support thinking efforts")
	}

	minimax, ok := reg.GetModel("opencode-go", "minimax-m3")
	if !ok {
		t.Fatal("expected to find opencode-go/minimax-m3")
	}
	if !minimax.SupportsThinkingEffort() {
		t.Fatal("expected minimax-m3 to support thinking efforts")
	}
	expectedMiniMax := []string{"enabled", "adaptive", "disabled"}
	if !slices.Equal(minimax.ThinkingEfforts, expectedMiniMax) {
		t.Fatalf("expected minimax-m3 efforts %v, got %v", expectedMiniMax, minimax.ThinkingEfforts)
	}

	yoloAuto, ok := reg.GetProvider("yolo-auto")
	if !ok {
		t.Fatal("expected to find yolo-auto provider")
	}
	if len(yoloAuto.Models) != 3 {
		t.Fatalf("expected 3 yolo-auto models, got %d", len(yoloAuto.Models))
	}
	for _, modelID := range []string{"qwen3.8-27b", "yolo", "yolo-small"} {
		alias, ok := reg.GetModel("yolo-auto", modelID)
		if !ok {
			t.Fatalf("expected to find yolo-auto/%s", modelID)
		}
		if alias.ContextWindow != 131072 {
			t.Fatalf("expected yolo-auto/%s context 131072, got %d", modelID, alias.ContextWindow)
		}
		if alias.SupportsThinkingEffort() {
			t.Fatalf("expected yolo-auto/%s to omit thinking efforts, got %v", modelID, alias.ThinkingEfforts)
		}
	}
}

func TestRegistry_GetModel(t *testing.T) {
	reg := &Registry{
		Providers: []Provider{
			{
				ID: "anthropic",
				Models: []Model{
					{ID: "claude-opus-4-6", ThinkingEfforts: []string{"low", "medium", "high", "max"}},
					{ID: "claude-haiku-4-5"},
				},
			},
		},
	}

	m, ok := reg.GetModel("anthropic", "claude-opus-4-6")
	if !ok {
		t.Fatal("expected to find claude-opus-4-6")
	}
	if !m.SupportsThinkingEffort() {
		t.Error("expected SupportsThinkingEffort() true")
	}

	haiku, ok := reg.GetModel("anthropic", "claude-haiku-4-5")
	if !ok {
		t.Fatal("expected to find claude-haiku-4-5")
	}
	if haiku.SupportsThinkingEffort() {
		t.Error("expected SupportsThinkingEffort() false for haiku")
	}

	_, ok = reg.GetModel("anthropic", "unknown")
	if ok {
		t.Error("expected GetModel to return false for unknown model")
	}

	_, ok = reg.GetModel("unknown", "claude-opus-4-6")
	if ok {
		t.Error("expected GetModel to return false for unknown provider")
	}
}

func TestResolveThinkingEffort(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		model    string
		effort   string
		want     string
		wantErr  bool
	}{
		{name: "known value", provider: "minimax", model: "MiniMax-M3", effort: "adaptive", want: "adaptive"},
		{name: "unknown model", provider: "openai-compatible", model: "custom", effort: "custom", want: "custom"},
		{name: "unsupported value", provider: "deepseek", model: "deepseek-v4-pro", effort: "medium", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolveThinkingEffort(tt.provider, tt.model, tt.effort)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ResolveThinkingEffort() error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("ResolveThinkingEffort() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGeminiAndKimiK31ProModels(t *testing.T) {
	reg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	for _, tt := range []struct {
		provider string
		model    string
		context  int
		efforts  []string
	}{
		{"opencode-go", "gemini-4-argon", 1048576, []string{"low", "medium", "high"}},
		{"moonshotai", "kimi-k3.1-pro", 1048576, []string{"low", "high", "max"}},
		{"opencode-go", "kimi-k3.1-pro", 1048576, []string{"low", "high", "max"}},
		{"moonshotai", "kimi-k3.2-flash", 1048576, []string{"low", "medium", "high", "xhigh", "max"}},
		{"opencode-go", "kimi-k3.2-flash", 1048576, []string{"low", "high", "max"}},
	} {
		t.Run(tt.provider+"/"+tt.model, func(t *testing.T) {
			model, ok := reg.GetModel(tt.provider, tt.model)
			if !ok {
				t.Fatalf("missing model %s/%s", tt.provider, tt.model)
			}
			if model.ContextWindow != tt.context {
				t.Errorf("context window = %d, want %d", model.ContextWindow, tt.context)
			}
			if !slices.Equal(model.ThinkingEfforts, tt.efforts) {
				t.Errorf("thinking efforts = %v, want %v", model.ThinkingEfforts, tt.efforts)
			}
		})
	}
}

func TestClaudeFable52Registry(t *testing.T) {
	reg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}

	for _, tt := range []struct {
		provider string
		model    string
	}{
		{"anthropic", "claude-fable-5-2"},
		{"amazon-bedrock", "global.anthropic.claude-fable-5-2"},
	} {
		t.Run(tt.provider, func(t *testing.T) {
			model, ok := reg.GetModel(tt.provider, tt.model)
			if !ok {
				t.Fatalf("missing model %s/%s", tt.provider, tt.model)
			}
			if model.Name != "Claude Fable 5.2" || model.ContextWindow != 1000000 {
				t.Errorf("unexpected model metadata: %+v", model)
			}
			wantEfforts := []string{"low", "medium", "high", "xhigh", "max"}
			if !slices.Equal(model.ThinkingEfforts, wantEfforts) {
				t.Errorf("thinking efforts = %v, want %v", model.ThinkingEfforts, wantEfforts)
			}
		})
	}
}

func TestGPT62ModelsRegistry(t *testing.T) {
	reg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}

	for _, tt := range []struct {
		provider string
		model    string
		name     string
		context  int
		efforts  []string
	}{
		{"openai", "gpt-6.2-astra", "GPT-6.2 Astra", 1050000, []string{"low", "medium", "high", "xhigh", "max"}},
		{"openai", "gpt-6.2-sol", "GPT-6.2 Sol", 1050000, []string{"low", "medium", "high", "xhigh", "max"}},
		{"openai-codex", "gpt-6.2-astra", "GPT-6.2 Astra", 872000, []string{"low", "medium", "high", "xhigh", "max", "ultra"}},
		{"openai-codex", "gpt-6.2-sol", "GPT-6.2 Sol", 872000, []string{"low", "medium", "high", "xhigh", "max", "ultra"}},
		{"openai-codex", "gpt-6-astra", "GPT-6 Astra", 872000, []string{"low", "medium", "high", "xhigh", "max", "ultra"}},
	} {
		t.Run(tt.provider+"/"+tt.model, func(t *testing.T) {
			model, ok := reg.GetModel(tt.provider, tt.model)
			if !ok {
				t.Fatalf("missing model %s/%s", tt.provider, tt.model)
			}
			if model.Name != tt.name || model.ContextWindow != tt.context {
				t.Errorf("unexpected model metadata: %+v", model)
			}
			if !slices.Equal(model.ThinkingEfforts, tt.efforts) {
				t.Errorf("thinking efforts = %v, want %v", model.ThinkingEfforts, tt.efforts)
			}
		})
	}
}
