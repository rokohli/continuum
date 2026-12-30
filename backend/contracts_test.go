package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"continuum/internal/tools"
	"gopkg.in/yaml.v3"
)

func TestDocsContractsAndDependencyPins(t *testing.T) {
	root := filepath.Clean("..")
	openapiPath := filepath.Join(root, "docs", "openapi.yaml")
	if _, err := os.Stat(openapiPath); os.IsNotExist(err) {
		t.Skip("repository root docs not present")
	}

	rawYAML, err := os.ReadFile(openapiPath)
	if err != nil {
		t.Fatalf("read openapi.yaml: %v", err)
	}
	var spec struct {
		OpenAPI string                            `yaml:"openapi"`
		Paths   map[string]map[string]interface{} `yaml:"paths"`
	}
	if err := yaml.Unmarshal(rawYAML, &spec); err != nil {
		t.Fatalf("parse openapi.yaml: %v", err)
	}
	if spec.OpenAPI != "3.1.0" {
		t.Fatalf("expected openapi 3.1.0, got %q", spec.OpenAPI)
	}

	apiGo, err := os.ReadFile("api.go")
	if err != nil {
		t.Fatalf("read api.go: %v", err)
	}
	routeRE := regexp.MustCompile(`"(GET|POST|PUT|PATCH|DELETE) (/[^"]+)"`)
	for _, match := range routeRE.FindAllStringSubmatch(string(apiGo), -1) {
		method, path := strings.ToLower(match[1]), match[2]
		if strings.HasPrefix(path, "/api/health/") || path == "/api/projects/{id}/codex-grant" {
			continue
		}
		var targets []string
		switch path {
		case "/api/auth/{mode}":
			targets = []string{"/auth/register", "/auth/login"}
		case "/api/runs/{id}/{decision}":
			targets = []string{"/runs/{id}/approve", "/runs/{id}/reject", "/runs/{id}/cancel", "/runs/{id}/reconcile", "/runs/{id}/resume"}
		default:
			targets = []string{strings.TrimPrefix(path, "/api")}
		}
		for _, target := range targets {
			methods, ok := spec.Paths[target]
			if !ok {
				t.Errorf("openapi.yaml missing path %s (from %s %s)", target, match[1], path)
				continue
			}
			if _, ok := methods[method]; !ok {
				t.Errorf("openapi.yaml missing method %s on %s", method, target)
			}
		}
	}

	apiDoc, err := os.ReadFile(filepath.Join(root, "docs", "api.md"))
	if err != nil {
		t.Fatalf("read docs/api.md: %v", err)
	}
	docText := string(apiDoc)
	yamlText := string(rawYAML)
	for tool := range toolRegistry {
		if !strings.Contains(docText, "`"+tool+"`") {
			t.Errorf("docs/api.md missing tool %q", tool)
		}
		if !strings.Contains(yamlText, tool) {
			t.Errorf("docs/openapi.yaml missing tool %q", tool)
		}
	}

	for _, pkgRel := range []string{"runner/package.json", "frontend/package.json"} {
		rawPkg, err := os.ReadFile(filepath.Join(root, pkgRel))
		if err != nil {
			t.Fatalf("read %s: %v", pkgRel, err)
		}
		var pkg struct {
			Dependencies    map[string]string `json:"dependencies"`
			DevDependencies map[string]string `json:"devDependencies"`
		}
		if err := json.Unmarshal(rawPkg, &pkg); err != nil {
			t.Fatalf("parse %s: %v", pkgRel, err)
		}
		for name, version := range pkg.Dependencies {
			if strings.EqualFold(strings.TrimSpace(version), "latest") {
				t.Errorf("%s dependency %q uses floating 'latest' tag", pkgRel, name)
			}
		}
		for name, version := range pkg.DevDependencies {
			if strings.EqualFold(strings.TrimSpace(version), "latest") {
				t.Errorf("%s devDependency %q uses floating 'latest' tag", pkgRel, name)
			}
		}
	}
}

func TestToolSpecsFrontendAndSchemaParity(t *testing.T) {
	root := filepath.Clean("..")
	genPath := filepath.Join(root, "frontend", "app", "tool-specs.generated.ts")
	rawGen, err := os.ReadFile(genPath)
	if err != nil {
		if os.IsNotExist(err) {
			t.Skip("frontend/app/tool-specs.generated.ts not present")
		}
		t.Fatalf("read %s: %v", genPath, err)
	}
	if want := tools.RenderTypeScriptSpec(); string(rawGen) != want {
		t.Fatalf("tool-specs.generated.ts drifted from internal/tools; regenerate with go run ./cmd/gentools")
	}

	checks := []struct {
		rel      string
		mustHave string
	}{
		{"frontend/app/api.ts", `generatedTools`},
		{"frontend/app/action-review.tsx", `generatedFileActionLabels`},
		{"frontend/app/personal-actions.tsx", `generatedWorkflowTools`},
		{"frontend/app/views/coding-runs.tsx", `generatedActionFields`},
	}
	for _, check := range checks {
		raw, err := os.ReadFile(filepath.Join(root, check.rel))
		if err != nil {
			t.Fatalf("read %s: %v", check.rel, err)
		}
		if !strings.Contains(string(raw), check.mustHave) {
			t.Errorf("%s must consume %s from ./tool-specs.generated", check.rel, check.mustHave)
		}
	}
}
