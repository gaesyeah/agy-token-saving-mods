package catalog

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseAndClamp(t *testing.T) {
	sample := strings.Join([]string{
		"\r⠋ Fetching...\r⠙ Fetching...\rgemini-4-neon-high             Gemini 4 Neon (High)",
		"gemini-4-neon-xhigh            Gemini 4 Neon (XHigh)",
		"gemini-4-neon-low              Gemini 4 Neon (Low)",
		"gemini-4-neon-medium           Gemini 4 Neon (Medium)",
		"gemini-4-carbon-low            Gemini 4 Carbon (Low)",
		"gemini-4-carbon-high           Gemini 4 Carbon (High)",
		"gemini-pro-orchestrator-neon   Orchestrator (Neon)",
		"gpt-oss-120b-medium            GPT-OSS 120B (Medium)",
	}, "\n")

	fams := ParseAgyModelsOutput(sample)
	if !reflect.DeepEqual(fams["gemini-4-neon"], []string{"low", "medium", "high", "xhigh"}) {
		t.Fatalf("unexpected neon levels: %v", fams["gemini-4-neon"])
	}
	if !reflect.DeepEqual(fams["gemini-4-carbon"], []string{"low", "high"}) {
		t.Fatalf("unexpected carbon levels: %v", fams["gemini-4-carbon"])
	}
	if !reflect.DeepEqual(fams["gpt-oss-120b"], []string{"medium"}) {
		t.Fatalf("unexpected gpt-oss levels: %v", fams["gpt-oss-120b"])
	}
	if _, ok := fams["gemini-pro-orchestrator-neon"]; ok {
		t.Fatal("orchestrator alias should not appear in families")
	}

	if got := ClampEffort("max", "gemini-4-neon-high", fams); got != "xhigh" {
		t.Fatalf("expected xhigh, got %q", got)
	}
	if got := ClampEffort("medium", "gemini-4-carbon-high", fams); got != "low" {
		t.Fatalf("expected low, got %q", got)
	}
	if got := ClampEffort("xhigh", "gpt-oss-120b-medium", fams); got != "medium" {
		t.Fatalf("expected medium, got %q", got)
	}
	if got := ClampEffort("xhigh", "brand-new-model-9", fams); got != "xhigh" {
		t.Fatalf("expected xhigh fallback, got %q", got)
	}
}
