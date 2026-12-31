package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestProjectNotesSurfaceCitedDecisionsAndBacklog(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	folder := "/Users/test/Continuum"
	frontmatter := "---\nproject: example/atlas\nproject_memory: "
	log := frontmatter + "decisions\n---\n# Execution decisions\n\n" +
		"- Keep the current rollback policy.\n```md\n- Ignore this example.\n```\n" +
		"<!-- Private example — skip\n- Ignore this comment.\n-->\n" +
		"## Old checkpoint\n- Ignore historical notes.\n"
	backlog := frontmatter + "backlog\n---\n# Backlog\n\n" + strings.Repeat("Background text.\n", 140) +
		"%% Hidden checklist — skip\n- [ ] Hidden task\n%%\n" +
		"- [ ] **P0-01 · Validate release** — Blocked / Confirmed\n" +
		"  - **Dependencies/blockers:** Waiting for release credentials.\n" +
		"  - [ ] Nested item stays outside the overview.\n" +
		"- [x] **Closed checklist entry** — Complete\n"
	sync := func(backlog, log string) {
		files := []map[string]string{
			{"path": folder + "/Backlog.md", "contentBase64": base64.StdEncoding.EncodeToString([]byte(backlog))},
			{"path": folder + "/Decisions.md", "contentBase64": base64.StdEncoding.EncodeToString([]byte(log))},
		}
		owner.call("POST", "connections/files/host-sync", map[string]any{"folders": []string{folder}, "files": files}, 200, nil)
	}
	sync(backlog, log)
	var project string
	if err := a.db.QueryRow(t.Context(), "SELECT id FROM entities WHERE owner=$1 AND kind='repository' AND identifier='example/atlas'", owner.owner).Scan(&project); err != nil {
		t.Fatal(err)
	}
	type evidence struct{ Source, Statement string }
	var timeline struct {
		Events, Blockers []evidence
		BacklogItems     []evidence `json:"backlog_items"`
		NextTasks        []evidence `json:"next_tasks"`
	}
	path := "projects/" + project + "?view=current-decisions"
	owner.call("GET", path, nil, 200, &timeline)
	if len(timeline.Events) != 1 || timeline.Events[0].Statement != "Keep the current rollback policy." {
		t.Fatalf("decision note was missing or picked up examples/history: %+v", timeline.Events)
	}
	if len(timeline.BacklogItems) != 1 || timeline.BacklogItems[0].Statement != "P0-01 · Validate release" ||
		len(timeline.Blockers) != 1 || timeline.Blockers[0].Statement != "Blocker: P0-01 · Validate release — Waiting for release credentials." || len(timeline.NextTasks) != 0 {
		t.Fatalf("backlog facts lost their state: %+v", timeline)
	}
	var source struct {
		Body     string
		Metadata struct{ FileSection int }
	}
	owner.call("GET", "sources/"+timeline.Blockers[0].Source, nil, 200, &source)
	if source.Metadata.FileSection < 2 || !strings.Contains(source.Body, "Waiting for release credentials.") {
		t.Fatalf("blocker points to the wrong file section: %+v", source)
	}
	sync(strings.ReplaceAll(backlog, "- [ ] **", "- [x] **"), log)
	owner.call("GET", path, nil, 200, &timeline)
	if len(timeline.BacklogItems) != 0 || len(timeline.Blockers) != 0 || len(timeline.Events) != 1 {
		t.Fatalf("closing the backlog entry retained old facts: %+v", timeline)
	}
}

func TestProjectDecisionNotesPreserveDatabaseResolution(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	folder := "/Users/test/Continuum"
	postgres := "We decided to use PostgreSQL for Atlas."
	mysql := "We decided to use MySQL for Atlas."
	sync := func(decisions string) {
		t.Helper()
		body := "---\nproject: example/atlas\nproject_memory: decisions\n---\n# Decisions\n" + decisions
		owner.call("POST", "connections/files/host-sync", map[string]any{
			"folders": []string{folder},
			"files": []map[string]string{
				{"path": folder + "/Decisions.md", "contentBase64": base64.StdEncoding.EncodeToString([]byte(body))},
			},
		}, 200, nil)
	}
	sync("- " + postgres + "\n- " + mysql + "\n")

	var queue []struct{ ID, Resolution string }
	owner.call("GET", "memory?view=review", nil, 200, &queue)
	if len(queue) != 1 || queue[0].Resolution != "needs_review" {
		t.Fatalf("expected one database decision conflict, got %+v", queue)
	}

	var choices []competingDecision
	owner.call("GET", "memory/"+queue[0].ID+"/resolution", nil, 200, &choices)
	if len(choices) != 2 || choices[0].Source == "" || choices[0].Source != choices[1].Source {
		t.Fatalf("expected both decisions linked to the note, got %+v", choices)
	}
	statements := []string{choices[0].Statement, choices[1].Statement}
	if !slices.Contains(statements, postgres) || !slices.Contains(statements, mysql) {
		t.Fatalf("unexpected decision choices: %+v", choices)
	}

	replacement := "2026-12-20: We decided to migrate to PostgreSQL."
	sync("- 2026-12-19: " + mysql + "\n- " + replacement + "\n")
	var project string
	if err := a.db.QueryRow(t.Context(), "SELECT id FROM entities WHERE owner=$1 AND kind='repository' AND identifier='example/atlas'", owner.owner).Scan(&project); err != nil {
		t.Fatal(err)
	}
	var timeline struct {
		Events []struct{ Statement, Resolution string }
	}
	owner.call("GET", "projects/"+project+"?view=decisions", nil, 200, &timeline)
	resolutions := map[string]string{}
	for _, event := range timeline.Events {
		resolutions[event.Statement] = event.Resolution
	}
	if resolutions[replacement] != "current" || resolutions["2026-12-19: "+mysql] != "superseded" {
		t.Fatalf("expected the dated migration to supersede MySQL, got %+v", timeline.Events)
	}
	owner.call("GET", "projects/"+project+"?view=current-decisions", nil, 200, &timeline)
	if len(timeline.Events) != 1 || timeline.Events[0].Statement != replacement {
		t.Fatalf("expected only the migration in current decisions, got %+v", timeline.Events)
	}
}

func TestProjectNoteCitationsContainTheCompleteDecision(t *testing.T) {
	decision := "Use the existing rollout process. " + strings.Repeat("Check café status. ", 43) +
		"Roll back if the replica falls behind."
	body := "---\nproject: example/atlas\nproject_memory: decisions\n---\n" +
		strings.Repeat("é", 1300) + "\n# Decisions\n- " + decision + "\n" + strings.Repeat("Next. ", 600)
	sections := 0
	sources, _, _, err := indexFileSections(t.Context(), ".md", "markdown", "Decisions.md", []byte(body),
		time.Time{}, "hash", "checkpoint", 0, &sections)
	if err != nil {
		t.Fatal(err)
	}
	var rebuilt strings.Builder
	citations := 0
	for _, source := range sources {
		rebuilt.WriteString(source.Body)
		for _, fact := range source.Meta.ProjectFacts {
			if fact.Quote != decision || !strings.Contains(source.Body, fact.Quote) {
				t.Fatalf("section %d does not contain the stored decision excerpt", source.Meta.FileSection)
			}
			citations++
		}
	}
	if citations != 1 || rebuilt.String() != body {
		t.Fatalf("expected one complete citation and the original file text, got %d citations", citations)
	}
}

func TestFileNotePropertiesAndReferences(t *testing.T) {
	body := "---\r\nproject: Atlas\r\ntags: [design, implementation]\r\nrelated: '[[Project Log#Recent]]'\r\n---\r\n" +
		"See [[Decisions/Launch|launch plan]] and ![[media/Sketch.png]].\n" +
		"![[media/Sketch.png]] [[../private]] \\[[Literal]] `[[Inline]]` %%[[Obsidian comment]]%%\n" +
		"```md\n[[Example]]\n```\n"
	note := readFileNote(body)
	if note == nil || !slices.Equal(note.Properties["tags"], []string{"design", "implementation"}) ||
		!slices.Equal(note.Links, []string{"Decisions/Launch.md", "Project Log.md"}) ||
		!slices.Equal(note.Attachments, []string{"media/Sketch.png"}) {
		t.Fatalf("unexpected vault metadata: %+v", note)
	}
	if readFileNote("# Ordinary Markdown\nA plain paragraph.") != nil {
		t.Fatal("ordinary Markdown acquired vault metadata")
	}
}

func TestIndexedFileNotesResolveOnlyAuthorizedLinks(t *testing.T) {
	a := fixtureApp(t)
	owner, other := register(t, a), register(t, a)
	ctx, root := t.Context(), t.TempDir()
	t.Setenv("CONTINUUM_FILES_OWNER", owner.owner)
	t.Setenv("CONTINUUM_FILES_PATH", root)
	for name, body := range map[string]string{
		"vault/Plan.md":     "---\nproject: Atlas\n---\n# Plan\n[[Overview]] [[Shared]] [[a/Shared]] [[private/Hidden]] ![[chart.png]]",
		"vault/Overview.md": "# Overview\nSee [[Plan#Today]].",
		"vault/a/Shared.md": "# First shared note",
		"vault/b/Shared.md": "# Second shared note",
		"private/Hidden.md": "# Outside approved vault",
	} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	owner.call("POST", "connections/files/connect", map[string]any{"selected": []string{"vault"}}, 200, nil)
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	var src, connection string
	if err := a.db.QueryRow(ctx, `SELECT id,connection FROM sources WHERE owner=$1 AND metadata->>'FilePath'='vault/Plan.md'`, owner.owner).Scan(&src, &connection); err != nil {
		t.Fatal(err)
	}
	type details struct {
		Properties  map[string][]string
		Links       []indexedNote
		Backlinks   []indexedNote
		Attachments []string
	}
	var note details
	endpoint := "sources/" + src + "/note"
	owner.call("GET", endpoint, nil, 200, &note)
	if !slices.Equal(note.Properties["project"], []string{"Atlas"}) ||
		len(note.Links) != 2 || note.Links[0].Path != "vault/Overview.md" || note.Links[1].Path != "vault/a/Shared.md" ||
		len(note.Backlinks) != 1 || note.Backlinks[0].ID != note.Links[0].ID || !slices.Equal(note.Attachments, []string{"chart.png"}) {
		t.Fatalf("relationships did not reflect the approved vault: %+v", note)
	}
	other.call("GET", endpoint, nil, 404, nil)
	if err := os.WriteFile(filepath.Join(root, "vault/Overview.md"), []byte("# Overview\nThe link was removed."), 0600); err != nil {
		t.Fatal(err)
	}
	owner.call("POST", "connections/"+connection+"/sync", nil, 200, nil)
	if err := a.schedule(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	owner.call("GET", endpoint, nil, 200, &note)
	if len(note.Backlinks) != 0 || len(note.Links) != 2 {
		t.Fatalf("retained a stale backlink after edit: %+v", note)
	}
}

func TestFileNoteEdgeCasesAndEscaping(t *testing.T) {
	body := "---\nproject: Atlas\n---\n" +
		"| [[Decisions/Launch\\|launch plan]] | [[Overview#Today|today's overview]] |\n" +
		"\\\\[[RealEscaped]] \\[[Literal]] `` `[[DoubleTick]]` `` [[AfterCode]]\n" +
		"[[.hidden/Secret]] ![[.hidden/Secret.png]] ![[../outside.png]] ![[media/ok.png]]\n" +
		"````md\n```\n[[InsideFourTickFence]]\n```\n<!-- comment inside fence\n````\n" +
		"See [[AfterFence]].\n<!-- end comment -->\n"
	note := readFileNote(body)
	if note == nil {
		t.Fatal("expected parsed file note")
	}
	wantLinks := []string{
		"Decisions/Launch.md",
		"Overview.md",
		"RealEscaped.md",
		"AfterCode.md",
		"AfterFence.md",
	}
	if !slices.Equal(note.Links, wantLinks) {
		t.Fatalf("unexpected links: got %v want %v", note.Links, wantLinks)
	}
	if !slices.Equal(note.Attachments, []string{"media/ok.png"}) {
		t.Fatalf("unexpected attachments (hidden/traversal must be rejected): %v", note.Attachments)
	}
}

func TestIndexedFileNotesVaultIsolationCaseAndMarkdownExt(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	ctx, root := t.Context(), t.TempDir()
	t.Setenv("CONTINUUM_FILES_OWNER", owner.owner)
	t.Setenv("CONTINUUM_FILES_PATH", root)
	for name, body := range map[string]string{
		"vaultA/Plan.md":           "# Plan\n[[guide]] [[Shared]] [[VaultBOnly]] [[vaultB/VaultBOnly]] [[DUP]] ![[diagram.png]]",
		"vaultA/Guide.markdown":    "# Guide in .markdown",
		"vaultA/a/Shared.md":       "# Shared A",
		"vaultA/b/Shared.md":       "# Shared B",
		"vaultA/a/Neighbor.md":     "# Neighbor\nLinks same-folder [[Shared]].",
		"vaultA/CaseBack.md":       "# CaseBack\nPoints to [[plan#Section|the plan]].",
		"vaultA/MixedA/Dup.md":     "# Dup Upper",
		"vaultA/MixedB/dup.md":     "# Dup Lower",
		"vaultB/VaultBOnly.md":     "# Other Vault\nCross-vault [[Plan]] [[vaultA/Plan]].",
	} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	owner.call("POST", "connections/files/connect", map[string]any{"selected": []string{"vaultA", "vaultB"}}, 200, nil)
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	sourceID := func(rel string) string {
		t.Helper()
		var id string
		if err := a.db.QueryRow(ctx, `SELECT id FROM sources WHERE owner=$1 AND metadata->>'FilePath'=$2 AND metadata->>'FileSection'='1'`, owner.owner, rel).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	type details struct {
		Links       []indexedNote
		Backlinks   []indexedNote
		Attachments []string
	}
	var plan details
	owner.call("GET", "sources/"+sourceID("vaultA/Plan.md")+"/note", nil, 200, &plan)
	if len(plan.Links) != 1 || plan.Links[0].Path != "vaultA/Guide.markdown" {
		t.Fatalf("expected only vaultA/Guide.markdown resolved (no ambiguous/cross-vault links), got %+v", plan.Links)
	}
	if len(plan.Backlinks) != 1 || plan.Backlinks[0].Path != "vaultA/CaseBack.md" {
		t.Fatalf("expected only same-vault case-insensitive backlink CaseBack.md, got %+v", plan.Backlinks)
	}
	if !slices.Equal(plan.Attachments, []string{"diagram.png"}) {
		t.Fatalf("unexpected attachments: %+v", plan.Attachments)
	}
	var sharedA details
	owner.call("GET", "sources/"+sourceID("vaultA/a/Shared.md")+"/note", nil, 200, &sharedA)
	if len(sharedA.Backlinks) != 1 || sharedA.Backlinks[0].Path != "vaultA/a/Neighbor.md" {
		t.Fatalf("expected only same-folder Neighbor.md backlink (ambiguous Plan.md excluded), got %+v", sharedA.Backlinks)
	}
}

func TestIndexedFileNotesRootlessDotVaultBacklinks(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	ctx, root := t.Context(), t.TempDir()
	t.Setenv("CONTINUUM_FILES_OWNER", owner.owner)
	t.Setenv("CONTINUUM_FILES_PATH", root)
	for name, body := range map[string]string{
		"Plan.md":     "# Root Plan\n",
		"sub/Ref.md":  "# Ref\nSee [[Plan]] and [[lan]].\n",
		"sub/Lane.md": "# Lane\n",
	} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	owner.call("POST", "connections/files/connect", map[string]any{"selected": []string{"."}}, 200, nil)
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := a.db.QueryRow(ctx, `SELECT id FROM sources WHERE owner=$1 AND metadata->>'FilePath'='Plan.md' AND metadata->>'FileSection'='1'`, owner.owner).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var note struct{ Backlinks []indexedNote }
	owner.call("GET", "sources/"+id+"/note", nil, 200, &note)
	if len(note.Backlinks) != 1 || note.Backlinks[0].Path != "sub/Ref.md" {
		t.Fatalf("expected sub/Ref.md backlink for rootless dot vault, got %+v", note.Backlinks)
	}
}
