//go:build linux

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHomeErgonomicsEndToEndSteeringAutoReadAndBackfill(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")

	const relPath = "work/plan.md"
	const original = "# Plan\n- Keep baseline item\n"
	const appended = "- Review PR #42"
	f.check(os.WriteFile(filepath.Join(f.root, relPath), []byte(original), 0600))

	_, err := f.a.db.Exec(t.Context(), `UPDATE connections SET scopes=$2 WHERE owner=$1 AND provider='gmail'`,
		f.user.owner, gmailRead+" "+gmailCompose+" "+gmailSend)
	f.check(err)
	_, err = f.a.db.Exec(t.Context(), `INSERT INTO connections(owner,provider,credential,account,scopes,config,status)
 VALUES($1,'github',$2,'fixture-gh','repo','{"selected":["acme/frontend","acme/backend"]}'::jsonb,'connected')`,
		f.user.owner, f.a.seal([]byte(`{"access":"gh-fixture"}`), f.user.owner+":github"))
	f.check(err)

	var (
		emailStep    int
		commentStep  int
		mismatchStep int
		fileStep     int
		commentPosts int
		commentBody  string
	)

	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if res := githubRepositoryFixture(r, "acme/frontend", 1301); res != nil {
			return res, nil
		}
		if res := githubRepositoryFixture(r, "acme/backend", 1302); res != nil {
			return res, nil
		}
		if r.URL.Host == "api.github.com" && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/issues/41/comments") {
			commentPosts++
			var reqBody struct{ Body string }
			f.check(json.NewDecoder(r.Body).Decode(&reqBody))
			commentBody = reqBody.Body
			return respond(201, `{"id":411,"html_url":"https://github.com/acme/frontend/issues/41#issuecomment-411","issue_url":"https://api.github.com/repos/acme/frontend/issues/41","body":`+jsonString(commentBody)+`}`), nil
		}
		if r.URL.Host == "api.github.com" && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/issues/comments/411") {
			return respond(200, `{"id":411,"html_url":"https://github.com/acme/frontend/issues/41#issuecomment-411","issue_url":"https://api.github.com/repos/acme/frontend/issues/41","body":`+jsonString(commentBody)+`}`), nil
		}
		if r.URL.Host != "localhost:11434" {
			return f.provider(r)
		}
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"fixture"}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/chat":
			var req struct{ Messages []struct{ Content string } }
			f.check(json.NewDecoder(r.Body).Decode(&req))
			last := req.Messages[len(req.Messages)-1].Content
			_, latestReq, _ := strings.Cut(last, "\n\nLatest user request:\n")
			switch {
			case strings.Contains(latestReq, "Send an email to team@example.test"):
				emailStep++
				if emailStep == 1 {
					return homeModelResponse(`{"use":"plan","steps":[{"tool":"email.draft","payload":{"to":"team@example.test","subject":"Status","body":"Ready"}}]}`), nil
				}
				if !strings.Contains(last, "email.send") {
					t.Errorf("expected steer error mentioning email.send in toolResults, got %s", last)
				}
				return homeModelResponse(`{"use":"plan","steps":[{"tool":"email.send","payload":{"to":"team@example.test","subject":"Status","body":"Ready"}}]}`), nil

			case strings.Contains(latestReq, "Comment on acme/frontend#41 about the changes in acme/backend"):
				mismatchStep++
				if mismatchStep == 1 {
					// Mismatched repo with missing number must NOT receive #41.
					return homeModelResponse(`{"use":"run","tool":"github.comment","payload":{"repository":"acme/backend","body":"Follow-up"}}`), nil
				}
				if !strings.Contains(last, `Invalid GitHub issue number \"\"`) && !strings.Contains(last, `Invalid GitHub issue number ""`) {
					t.Errorf("expected empty issue number rejection for mismatched repo, got %s", last)
				}
				return homeModelResponse(`{"use":"run","tool":"github.comment","payload":{"repository":"frontend","body":"Proposal only"}}`), nil

			case strings.Contains(latestReq, "Post a comment on GitHub issue #41 in acme/frontend"):
				commentStep++
				if commentStep == 1 {
					return homeModelResponse(`{"use":"plan","steps":[{"tool":"github.issue","payload":{"repository":"acme/frontend","title":"41","body":"Proposal only"}}]}`), nil
				}
				if !strings.Contains(last, "github.comment") {
					t.Errorf("expected steer error mentioning github.comment, got %s", last)
				}
				return homeModelResponse(`{"use":"run","tool":"github.comment","payload":{"repository":"acme/frontend#41","number":"#41","body":"Proposal only"}}`), nil

			case strings.Contains(latestReq, "Append "+appended+" to "+relPath):
				fileStep++
				if fileStep == 1 {
					// First attempt has not seen the existing file contents.
					return homeModelResponse(`{"use":"plan","steps":[{"tool":"file.edit","payload":{"file":{"path":"` + relPath + `"},"body":"` + appended + `"}}]}`), nil
				}
				if !strings.Contains(last, "Keep baseline item") {
					t.Errorf("expected auto-read document body to be returned to planner, got %s", last)
				}
				updated := original + appended + "\n"
				return homeModelResponse(`{"use":"plan","steps":[{"tool":"file.edit","payload":{"file":{"path":"` + relPath + `"},"body":` + jsonString(updated) + `}}]}`), nil
			}
			return homeModelResponse(`{"use":"answer","text":"Unexpected request"}`), nil
		}
		return f.provider(r)
	})

	// 1. email.draft steered to email.send, then single-step plan bridged to standalone run.
	emailReply := f.home(homeInput{Message: `Send an email to team@example.test with subject "Status" and body "Ready".`})
	if emailReply.Run == "" || emailStep != 2 {
		t.Fatalf("expected steered email.send run in 2 steps, got reply=%+v steps=%d", emailReply, emailStep)
	}
	var emailRun struct {
		Tool    string `json:"tool"`
		State   string `json:"state"`
		Payload struct {
			To, Subject, Body string
		} `json:"payload"`
	}
	f.user.call("GET", "runs/"+emailReply.Run, nil, 200, &emailRun)
	if emailRun.Tool != "email.send" || emailRun.State != "approval" || emailRun.Payload.To != "team@example.test" {
		t.Fatalf("unexpected persisted email.send run: %+v", emailRun)
	}

	// 2. Multi-repo prompt rejects mismatched repo backfill, then normalizes short matching repo.
	mismatchReply := f.home(homeInput{Message: `Comment on acme/frontend#41 about the changes in acme/backend.`})
	if mismatchReply.Run == "" || mismatchStep != 2 {
		t.Fatalf("expected mismatched repo rejection then matching run, got reply=%+v steps=%d", mismatchReply, mismatchStep)
	}
	var mismatchRun struct {
		Tool    string `json:"tool"`
		Hash    string `json:"payload_hash"`
		State   string `json:"state"`
		Payload struct {
			Repository, Number, Body string
		} `json:"payload"`
	}
	f.user.call("GET", "runs/"+mismatchReply.Run, nil, 200, &mismatchRun)
	if mismatchRun.Tool != "github.comment" || mismatchRun.Payload.Repository != "acme/frontend" || mismatchRun.Payload.Number != "41" {
		t.Fatalf("unexpected persisted github.comment run: %+v", mismatchRun)
	}

	// 3. Explicit issue comment steers github.issue to github.comment, approves, and executes.
	commentReply := f.home(homeInput{Message: `Post a comment on GitHub issue #41 in acme/frontend saying "Proposal only".`})
	if commentReply.Run == "" || commentStep != 2 {
		t.Fatalf("expected steered github.comment run, got reply=%+v steps=%d", commentReply, commentStep)
	}
	var commentRun struct {
		Tool    string `json:"tool"`
		Hash    string `json:"payload_hash"`
		State   string `json:"state"`
		Payload struct {
			Repository, Number, Body string
		} `json:"payload"`
	}
	f.user.call("GET", "runs/"+commentReply.Run, nil, 200, &commentRun)
	if commentRun.Tool != "github.comment" || commentRun.Payload.Repository != "acme/frontend" || commentRun.Payload.Number != "41" {
		t.Fatalf("unexpected persisted steered github.comment run: %+v", commentRun)
	}
	f.user.call("POST", "runs/"+commentReply.Run+"/approve", map[string]string{"hash": commentRun.Hash}, 200, nil)
	f.work()
	f.user.call("GET", "runs/"+commentReply.Run, nil, 200, &commentRun)
	if commentRun.State != "verified" || commentPosts != 1 {
		t.Fatalf("expected verified github.comment run, got state=%s posts=%d", commentRun.State, commentPosts)
	}

	// 4. Incremental file.edit auto-reads contents back to planner, preserves existing content, executes on disk.
	fileReply := f.home(homeInput{Message: "Append " + appended + " to " + relPath})
	if fileReply.Workflow == "" || fileStep != 2 {
		t.Fatalf("expected 2-step auto-read + edit workflow, got reply=%+v steps=%d", fileReply, fileStep)
	}
	wf := f.load(fixtureWorkflow{ID: fileReply.Workflow}, "awaiting_approval", "approval")
	f.approveHome(wf)
	f.work()
	f.load(wf, "completed", "verified")
	gotBytes, err := os.ReadFile(filepath.Join(f.root, relPath))
	f.check(err)
	if got := string(gotBytes); got != original+appended+"\n" {
		t.Fatalf("expected existing content preserved plus appended item, got %q", got)
	}
}
