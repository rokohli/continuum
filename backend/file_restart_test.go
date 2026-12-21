//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func mutateRestartFixtureFile(t *testing.T, a *app, target string, apply bool) {
	t.Helper()
	ctx := t.Context()
	j := restartFixtureJob(t, a, target)
	r := runRecord{ID: target, Owner: j.owner}
	err := a.db.QueryRow(ctx, `UPDATE runs SET state='executing',started_at=now()
 WHERE owner=$1 AND id=$2 AND state='queued' AND execute_until>now()
 RETURNING tool,workflow,payload`, r.Owner, r.ID).Scan(&r.Tool, &r.Workflow, &r.Payload)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	done, err := a.fileRunTransaction(ctx, tx, j, &r)
	if err != nil || done || r.Ref == "" {
		t.Fatalf("file staging did not commit before interruption: done=%t ref=%q err=%v", done, r.Ref, err)
	}
	if apply {
		ex, err := openFileExecution(r)
		if err != nil {
			t.Fatal(err)
		}
		defer ex.close()
		if _, state := ex.apply(r, true); state != "verified" {
			t.Fatalf("file mutation before interruption returned %s", state)
		}
	}
}

func TestFileRecoveryRestartMatrix(t *testing.T) {
	for _, tc := range []struct {
		tool, path, destination, want string
		stagedOnly                    bool
		interruption                  string
	}{
		{tool: "file.create", path: "work/review.md", want: "Approved text", stagedOnly: true},
		{tool: "file.create", path: "work/review.md", want: "Approved text"},
		{tool: "file.edit", path: "work/review.md", want: "Approved text"},
		{tool: "file.replace", path: "work/review.md", want: "Approved text"},
		{tool: "file.rename", path: "work/review.md", destination: "work/renamed.md", want: "Original text"},
		{tool: "file.move", path: "work/review.md", destination: "archive/moved.md", want: "Original text"},
		{tool: "file.mkdir", path: "work/review-folder"},
		{tool: "file.restore", path: "work/review.md", want: "Original text"},
		{tool: "file.create", path: "work/review.md", want: "Approved text", stagedOnly: true, interruption: "cancelled while staged"},
		{tool: "file.edit", path: "work/review.md", want: "Approved text", interruption: "changed on host after mutation"},
		{tool: "file.create", path: "work/review.md", want: "Approved text", stagedOnly: true, interruption: "approval expired after staging"},
		{tool: "file.edit", path: "work/review.md", want: "Approved text", interruption: "approval expired after mutation"},
	} {
		name := tc.tool
		if tc.stagedOnly {
			name += " after durable staging"
		}
		if tc.interruption != "" {
			name += " " + tc.interruption
		}
		t.Run(name, func(t *testing.T) {
			f := newPersonalFixture(t)
			source := filepath.Join(f.root, tc.path)
			output := source
			if tc.destination != "" {
				output = filepath.Join(f.root, tc.destination)
			}
			if tc.tool != "file.create" && tc.tool != "file.mkdir" {
				f.check(os.WriteFile(source, []byte("Original text"), 0600))
			}
			var p fixtureWorkflow
			singleStep := tc.tool == "file.restore"
			if singleStep {
				prior := f.plan(documentStep("file.edit", tc.path, "Edited text"))
				f.decide(prior, "approve", 200)
				f.work()
				edit := f.load(prior, "completed", "verified")
				p = f.request(workflowInput{Restore: edit.Steps[0].ID})
			} else {
				step := workflowStepInput{Tool: tc.tool, Payload: action{Body: tc.want, File: &fileAction{Path: tc.path, Destination: tc.destination}}}
				if tc.tool == "file.move" || tc.tool == "file.rename" {
					step.Payload.Body = ""
				}
				p = f.plan(documentStep("file.create", "work/before.md", "Verified first"), step,
					documentStep("file.create", "work/after.md", "Released after recovery"))
			}
			f.decide(p, "approve", 200)
			var stepID string
			if singleStep {
				stepID = f.load(p, "running", "queued").Steps[0].ID
			} else {
				f.work()
				stepID = f.load(p, "running", "verified", "queued", "approval").Steps[1].ID
			}
			mode := "file"
			if tc.stagedOnly {
				mode = "file_staged"
			}
			stopRestartFixtureWorker(t, "", mode, stepID)
			beforeRecovery, err := os.Stat(output)
			if tc.stagedOnly {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("staging changed the approved destination: %v", err)
				}
			} else {
				f.check(err)
			}
			if singleStep {
				f.load(p, "running", "executing")
			} else {
				f.load(p, "running", "verified", "executing", "approval")
			}

			switch tc.interruption {
			case "cancelled while staged":
				f.decide(p, "cancel", 200)
				expireRestartFixtureLease(f, stepID)
				f.work()
				f.load(p, "cancelled", "verified", "cancelled", "cancelled")
				for _, path := range []string{output, filepath.Join(f.root, "work/after.md")} {
					if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("cancelled file step wrote %s: %v", path, err)
					}
				}
				return
			case "changed on host after mutation":
				const hostEdit = "An independent host edit"
				f.check(os.WriteFile(output, []byte(hostEdit), 0600))
				expireRestartFixtureLease(f, stepID)
				f.work()
				f.load(p, "waiting", "verified", "uncertain", "approval")
				if _, err := os.Stat(filepath.Join(f.root, "work/after.md")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("file step ran after an uncertain result: %v", err)
				}
				body, err := os.ReadFile(output)
				f.check(err)
				if string(body) != hostEdit {
					t.Fatalf("recovery overwrote the host edit: %q", body)
				}
				return
			case "approval expired after staging", "approval expired after mutation":
				_, err := f.a.db.Exec(t.Context(), `UPDATE workflows SET expires_at=now()-interval '1 second'
 WHERE owner=$1 AND id=$2`, f.user.owner, p.ID)
				f.check(err)
				expireRestartFixtureLease(f, stepID)
				f.work()
				if _, err := os.Stat(filepath.Join(f.root, "work/after.md")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("an expired dependent step made a change: %v", err)
				}
				if tc.stagedOnly {
					f.load(p, "partially_completed", "verified", "expired", "expired")
					if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("an expired approval published a staged file: %v", err)
					}
				} else {
					f.load(p, "partially_completed", "verified", "verified", "expired")
					after, err := os.Stat(output)
					f.check(err)
					if !os.SameFile(beforeRecovery, after) {
						t.Fatal("read-back repeated the already applied file mutation")
					}
				}
				return
			}
			expireRestartFixtureLease(f, stepID)
			f.work()
			if singleStep {
				f.load(p, "completed", "verified")
			} else {
				f.load(p, "running", "verified", "verified", "queued")
				f.work()
				f.load(p, "completed", "verified", "verified", "verified")
			}
			afterRecovery, err := os.Stat(output)
			f.check(err)
			if !tc.stagedOnly && !os.SameFile(beforeRecovery, afterRecovery) {
				t.Fatal("recovery repeated the filesystem mutation")
			}
			if tc.tool == "file.mkdir" {
				if !afterRecovery.IsDir() {
					t.Fatal("expected the original created directory")
				}
			} else {
				body, err := os.ReadFile(output)
				f.check(err)
				if string(body) != tc.want {
					t.Fatalf("recovered contents = %q, want %q", body, tc.want)
				}
			}
			if tc.destination != "" {
				if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("move or rename left its original source: %v", err)
				}
			}
		})
	}
}
