package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMountFoldersListsDirectories(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"work", "approved", ".hidden", "notes.md"} {
		target := filepath.Join(root, name)
		if name == "notes.md" {
			if err := os.WriteFile(target, []byte("note"), 0600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.Mkdir(target, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "work"), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	folders, err := mountFolders(root)
	if err != nil || len(folders) != 2 || folders[0] != "approved" || folders[1] != "work" {
		t.Fatalf("folders: %v %v", folders, err)
	}
}
