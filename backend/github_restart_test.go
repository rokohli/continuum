//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const restartIssueEndpoint = "https://api.github.com/repositories/1201/issues/12"

func restartIssue() gitIssue {
	return gitIssue{Number: 12, Title: "Atlas checklist", Body: "Ready for review", State: "open"}
}

func TestGitHubWorkflowRecoversAfterWorkerProcessExit(t *testing.T) {
	f := newPersonalFixture(t)
	ctx := t.Context()
	f.connection("github", "", []string{"org/atlas"})
	f.deferProviderSync()
	receiptPath := filepath.Join(t.TempDir(), "issue.json")
	wrongReceipt := true
	renamed := false
	var readbacks int
	provider := transport(func(req *http.Request) (*http.Response, error) {
		if renamed && req.Method == http.MethodGet {
			switch req.URL.String() {
			case githubRepositoryByID(1201):
				return respond(200, `{"id":1201,"full_name":"org/atlas-renamed","owner":{"id":12}}`), nil
			case ghBase + "/repos/org/atlas":
				response := respond(http.StatusMovedPermanently, "{}")
				response.Header = http.Header{"Location": {githubRepositoryByID(1201)}}
				return response, nil
			}
		}
		if res := githubRepositoryFixture(req, "org/atlas", 1201); res != nil {
			return res, nil
		}
		if req.Method != http.MethodGet || req.URL.String() != restartIssueEndpoint {
			t.Fatalf("unexpected provider call after setup: %s %s", req.Method, req.URL)
		}
		issue := restartIssue()
		raw, err := os.ReadFile(receiptPath)
		if !errors.Is(err, os.ErrNotExist) {
			f.check(err)
			f.check(json.Unmarshal(raw, &issue))
			readbacks++
			if wrongReceipt {
				issue.Number = 99
			}
		}
		body, err := json.Marshal(issue)
		f.check(err)
		return respond(http.StatusOK, string(body)), nil
	})
	f.a.client.Transport = provider
	p := f.plan(
		documentStep("file.create", "work/before.md", "Write before the GitHub update"),
		workflowStepInput{Tool: "github.issue.update", Payload: action{Repository: "org/atlas", Number: "12", Status: "closed"}},
		documentStep("file.create", "work/after.md", "Write after the verified GitHub update"),
	)
	f.decide(p, "approve", 200)
	f.work()
	view := f.load(p, "running", "verified", "queued", "approval")
	beforePath := filepath.Join(f.root, "work/before.md")
	afterPath := filepath.Join(f.root, "work/after.md")
	originalFile, err := os.Stat(beforePath)
	f.check(err)

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestGitHubRestartWorkerProcess$")
	cmd.Env = append(os.Environ(), "CONTINUUM_GITHUB_RESTART_RECEIPT="+receiptPath)
	output, err := cmd.CombinedOutput()
	var exited *exec.ExitError
	if !errors.As(err, &exited) || exited.ExitCode() != 75 {
		t.Fatalf("worker did not exit after the accepted update: %v %s", err, output)
	}
	f.load(p, "running", "verified", "executing", "approval")
	stepID := view.Steps[1].ID
	var ref string
	f.check(f.a.db.QueryRow(ctx, `SELECT provider_ref FROM runs WHERE owner=$1 AND id=$2`, f.user.owner, stepID).Scan(&ref))
	if ref != "" {
		t.Fatalf("worker recorded a receipt before crashing: %q", ref)
	}
	renamed = true

	f.a = fixtureApp(t)
	// The replacement worker reads the same intercepted provider state.
	f.a.client.Transport = provider
	for attempt := 2; attempt <= 4; attempt++ {
		_, err := f.a.db.Exec(ctx, `UPDATE jobs SET available_at=now(),lease_until=now()-interval '1 second'
 WHERE owner=$1 AND target=$2 AND active`, f.user.owner, stepID)
		f.check(err)
		f.work()
		if attempt < 4 {
			f.load(p, "running", "verified", "executing", "approval")
		}
	}
	f.load(p, "waiting", "verified", "uncertain", "approval")
	if _, err := os.Stat(afterPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("downstream file ran before the reviewed issue was verified: %v", err)
	}
	f.decide(p, "retry", 409)
	wrongReceipt = false
	f.decide(p, "reconcile", 200)
	f.work()
	f.load(p, "running", "verified", "verified", "queued")
	f.work()
	f.load(p, "completed", "verified", "verified", "verified")

	f.check(f.a.db.QueryRow(ctx, `SELECT provider_ref FROM runs WHERE owner=$1 AND id=$2`, f.user.owner, stepID).Scan(&ref))
	persistedFile, err := os.Stat(beforePath)
	f.check(err)
	contents, err := os.ReadFile(afterPath)
	f.check(err)
	if ref != "12" || readbacks != 4 || !os.SameFile(originalFile, persistedFile) || string(contents) != "Write after the verified GitHub update" {
		t.Fatalf("unexpected recovery: receipt=%q read-backs=%d original file retained=%t downstream contents=%q",
			ref, readbacks, os.SameFile(originalFile, persistedFile), contents)
	}
}

func TestGitHubRestartWorkerProcess(t *testing.T) {
	path := os.Getenv("CONTINUUM_GITHUB_RESTART_RECEIPT")
	if path == "" {
		return
	}
	a := fixtureApp(t)
	a.client.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if res := githubRepositoryFixture(req, "org/atlas", 1201); res != nil {
			return res, nil
		}
		issue := restartIssue()
		if req.URL.String() == restartIssueEndpoint {
			switch req.Method {
			case http.MethodGet:
				body, err := json.Marshal(issue)
				if err != nil {
					t.Fatal(err)
				}
				return respond(http.StatusOK, string(body)), nil
			case http.MethodPatch:
				var patch struct{ Title, Body, State string }
				if err := json.NewDecoder(req.Body).Decode(&patch); err != nil || patch.Title != issue.Title || patch.Body != issue.Body || patch.State != "closed" {
					t.Fatalf("unexpected GitHub patch: %+v (%v)", patch, err)
				}
				issue.State = patch.State
				file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.NewEncoder(file).Encode(issue); err != nil {
					t.Fatal(err)
				}
				if err := file.Close(); err != nil {
					t.Fatal(err)
				}
				os.Exit(75)
			}
		}
		t.Fatalf("unexpected provider call in the interrupted worker: %s %s", req.Method, req.URL)
		return nil, fmt.Errorf("unexpected provider request")
	})
	if err := a.workOne(t.Context()); err != nil {
		t.Fatal(err)
	}
}
