package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegistryCompleteness(t *testing.T) {
	if len(Specs) != 20 || len(Registry) != 20 {
		t.Fatalf("expected 20 canonical tools, got specs=%d registry=%d", len(Specs), len(Registry))
	}
	seen := map[string]bool{}
	for _, spec := range Specs {
		if spec.Name == "" || spec.Description == "" || spec.UILabel == "" {
			t.Fatalf("incomplete tool spec: %+v", spec)
		}
		if seen[spec.Name] {
			t.Fatalf("duplicate tool spec %q", spec.Name)
		}
		seen[spec.Name] = true
	}
}

func TestSchemaFieldOrdering(t *testing.T) {
	homeRaw, err := json.Marshal(HomeSchema())
	if err != nil {
		t.Fatalf("marshal HomeSchema: %v", err)
	}
	homeText := string(homeRaw)
	if !strings.Contains(homeText, `"properties":{"use":{"enum":["plan"],"type":"string"}`) {
		t.Fatalf("expected HomeSchema plan variant to put use first, got snippet")
	}
	if !strings.Contains(homeText, `"properties":{"tool":{"enum":["calendar.create"],"type":"string"}`) {
		t.Fatalf("expected HomeSchema step variant to put tool first")
	}

	wfRaw, err := json.Marshal(WorkflowModelSchema(nil))
	if err != nil {
		t.Fatalf("marshal WorkflowModelSchema: %v", err)
	}
	wfText := string(wfRaw)
	if !strings.Contains(wfText, `"properties":{"action":{"enum":`) {
		t.Fatalf("expected WorkflowModelSchema step variant to put action before payload, got %s", wfText)
	}

	reviewRaw, err := json.Marshal(WorkflowModelSchema([]string{"E1", "E2"}))
	if err != nil {
		t.Fatalf("marshal review WorkflowModelSchema: %v", err)
	}
	if !strings.Contains(string(reviewRaw), `"enum":["E1","E2"]`) {
		t.Fatalf("expected review WorkflowModelSchema to include review IDs")
	}
}

func TestTypeScriptSpecsMatchRegistry(t *testing.T) {
	tsPath := filepath.Join("..", "..", "..", "frontend", "app", "tool-specs.generated.ts")
	raw, err := os.ReadFile(tsPath)
	if err != nil {
		if os.IsNotExist(err) {
			t.Skip("frontend/app/tool-specs.generated.ts not present")
		}
		t.Fatalf("read %s: %v", tsPath, err)
	}
	want := RenderTypeScriptSpec()
	if string(raw) != want {
		t.Fatalf("frontend/app/tool-specs.generated.ts is out of sync with backend/internal/tools\nwant:\n%s\ngot:\n%s", want, string(raw))
	}
}
