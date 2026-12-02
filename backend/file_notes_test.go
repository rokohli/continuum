package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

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
