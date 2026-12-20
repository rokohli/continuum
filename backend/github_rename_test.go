package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestGitHubRepositoryRenameRecovery(t *testing.T) {
	for _, selectedNewName := range []bool{false, true} {
		name := "approved alias still points to the repository"
		if selectedNewName {
			name = "renamed repository selected after reuse of the old name"
		}
		t.Run(name, func(t *testing.T) {
			a := fixtureApp(t)
			ctx := t.Context()
			user := register(t, a)
			credential, _ := json.Marshal(token{Access: "fixture"})
			const oldName, newName, account = "org/atlas", "org/atlas-renamed", "owner@example.test"
			var connectionID string
			if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,account,credential,config)
 VALUES($1,'github',$2,$3,'{"selected":["org/atlas"]}') RETURNING id`, user.owner, account,
				a.seal(credential, user.owner+":github")).Scan(&connectionID); err != nil {
				t.Fatal(err)
			}

			var run struct{ ID, Hash string }
			var writes, issueReads int
			var writesAllowed = true
			canonical := oldName
			ownerID := 12
			var aliasLocation = "https://unrelated.example/credentials"
			var reuseOldName bool
			root := githubRepositoryByID(1201)
			a.client.Transport = transport(func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("Authorization") != "Bearer fixture" {
					t.Fatal("request did not use the reviewed connection")
				}
				switch {
				case req.Method == http.MethodGet && req.URL.String() == ghBase+"/repos/"+oldName:
					if canonical == oldName {
						return respond(200, `{"id":1201,"full_name":"org/atlas","owner":{"id":12}}`), nil
					}
					if reuseOldName {
						return respond(200, `{"id":999,"full_name":"org/atlas"}`), nil
					}
					alias := respond(http.StatusMovedPermanently, "{}")
					alias.Header = http.Header{"Location": {aliasLocation}}
					return alias, nil
				case req.Method == http.MethodGet && req.URL.String() == root:
					return respond(200, fmt.Sprintf(`{"id":1201,"full_name":%q,"owner":{"id":%d}}`, canonical, ownerID)), nil
				case req.Method == http.MethodPost && req.URL.String() == root+"/issues":
					if !writesAllowed {
						t.Fatal("recovery attempted an issue write")
					}
					writes++
					var payload struct{ Title, Body string }
					if err := json.NewDecoder(req.Body).Decode(&payload); err != nil ||
						payload.Title != "Approved title" || payload.Body != "Approved body\n\n"+marker(run.ID) {
						t.Fatalf("write differed from the original approval: %+v (%v)", payload, err)
					}
					writesAllowed = false
					canonical = newName
					return nil, errors.New("fixture lost the response after accepting the issue")
				case req.Method == http.MethodGet && req.URL.Host == "api.github.com" && req.URL.Path == "/repositories/1201/issues":
					issueReads++
					body, _ := json.Marshal([]map[string]any{{
						"id": 701, "number": 42, "title": "Approved title", "body": "Approved body\n\n" + marker(run.ID),
						"html_url": "https://github.com/" + newName + "/issues/42",
					}})
					return respond(200, string(body)), nil
				}
				t.Fatalf("unexpected provider request %s %s", req.Method, req.URL)
				return nil, errors.New("unexpected fixture provider request")
			})

			user.call("POST", "runs", map[string]any{"connection": connectionID, "tool": "github.issue", "payload": action{
				Repository: oldName, RepositoryID: 999, RepositoryOwnerID: 999, Title: "Approved title", Body: "Approved body",
			}}, 201, &run)
			path := "runs/" + run.ID
			var view struct {
				State       string
				PayloadHash string `json:"payload_hash"`
				ProviderRef string `json:"provider_ref"`
				Payload     action
				Outcome     struct{ URL string }
			}
			user.call("GET", path, nil, 200, &view)
			if view.Payload.RepositoryID != 1201 || view.Payload.RepositoryOwnerID != 12 || view.PayloadHash != run.Hash {
				t.Fatalf("proposal failed to seal GitHub identity: %+v", view)
			}
			approval := map[string]string{"hash": run.Hash}
			user.call("POST", path+"/approve", approval, 200, nil)
			if err := a.workOne(ctx); err != nil {
				t.Fatal(err)
			}
			user.call("GET", path, nil, 200, &view)
			if view.State != "executing" || writes != 1 || issueReads != 0 {
				t.Fatalf("unexpected state after lost response: %s, writes=%d, issue reads=%d", view.State, writes, issueReads)
			}
			for range 3 {
				if _, err := a.db.Exec(ctx, `UPDATE jobs SET available_at=now(),lease_until=now()-interval '1 second'
 WHERE owner=$1 AND target=$2 AND active`, user.owner, run.ID); err != nil {
					t.Fatal(err)
				}
				if err := a.workOne(ctx); err != nil {
					t.Fatal(err)
				}
			}
			user.call("GET", path, nil, 200, &view)
			if view.State != "uncertain" || issueReads != 0 {
				t.Fatalf("untrusted alias escaped recovery bounds: %+v, issue reads=%d", view, issueReads)
			}
			user.call("POST", path+"/reconcile", approval, 409, nil)
			aliasLocation = githubRepositoryByID(999)
			user.call("POST", path+"/reconcile", approval, 409, nil)
			canonical = "other/atlas-renamed"
			user.call("POST", path+"/reconcile", approval, 409, nil)
			canonical = newName
			aliasLocation = root
			ownerID = 91
			user.call("POST", path+"/reconcile", approval, 409, nil)
			ownerID = 12
			if selectedNewName {
				reuseOldName = true
				user.call("POST", path+"/reconcile", approval, 409, nil)
				user.call("PATCH", "connections/"+connectionID, connectionConfig{Selected: []string{newName}, HistoryDays: 7}, 200, nil)
			}
			var reserved int
			if err := a.db.QueryRow(ctx, `SELECT workflow_retries FROM runs WHERE owner=$1 AND id=$2`, user.owner, run.ID).Scan(&reserved); err != nil {
				t.Fatal(err)
			}
			if reserved != 0 || issueReads != 0 {
				t.Fatalf("invalid destinations spent checks or read issues: %d, %d", reserved, issueReads)
			}
			user.call("POST", path+"/reconcile", map[string]string{"hash": strings.Repeat("0", 64)}, 409, nil)
			user.call("POST", path+"/reconcile", approval, 200, nil)
			if err := a.workOne(ctx); err != nil {
				t.Fatal(err)
			}
			user.call("GET", path, nil, 200, &view)
			if view.State != "verified" || writes != 1 || issueReads != 1 || view.ProviderRef != "42" ||
				view.PayloadHash != run.Hash || view.Payload.Repository != oldName || view.Payload.RepositoryID != 1201 || view.Payload.RepositoryOwnerID != 12 ||
				view.Outcome.URL != "https://github.com/"+newName+"/issues/42" {
				t.Fatalf("incorrect recovery result: %+v, writes=%d, issue reads=%d", view, writes, issueReads)
			}
			if !selectedNewName {
				legacy, _ := json.Marshal(action{Repository: oldName, Title: "Legacy title", Body: "Legacy body"})
				var legacyRun string
				if err := a.db.QueryRow(ctx, `INSERT INTO runs(owner,connection,tool,payload,payload_hash,state,reviewed_account,approved_at)
 VALUES($1,$2,'github.issue',$3,$4,'uncertain',$5,now()) RETURNING id`, user.owner, connectionID, legacy, digest(legacy), account).Scan(&legacyRun); err != nil {
					t.Fatal(err)
				}
				user.call("POST", "runs/"+legacyRun+"/reconcile", map[string]string{"hash": digest(legacy)}, 409, nil)
				canonical = oldName
				user.call("POST", "runs", map[string]any{"connection": connectionID, "tool": "github.issue", "payload": action{
					Repository: oldName, Title: "Separate approved title", Body: "Separate approved body",
				}}, 201, &run)
				canonical = newName
				path = "runs/" + run.ID
				user.call("POST", path+"/approve", map[string]string{"hash": run.Hash}, 200, nil)
				if err := a.workOne(ctx); err != nil {
					t.Fatal(err)
				}
				user.call("GET", path, nil, 200, &view)
				if view.State != "failed" || writes != 1 || issueReads != 1 {
					t.Fatalf("queued write crossed a rename: %+v, writes=%d, issue reads=%d", view, writes, issueReads)
				}
			}
		})
	}
}

func TestGitHubRenamedCommentReceiptUsesReviewedIssue(t *testing.T) {
	r := runRecord{ID: "reviewed-comment", Tool: "github.comment", Ref: "77", Payload: action{
		Repository: "org/atlas-renamed", RepositoryID: 1201, RepositoryOwnerID: 12, Number: "42", Body: "Approved comment",
	}}
	const canonicalIssue = ghBase + "/repos/org/atlas-renamed/issues/42"
	returnedIssue := ghBase + "/repos/org/atlas/issues/42"
	a := &app{client: &http.Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.String() != githubRepositoryByID(1201)+"/issues/comments/77" {
			t.Fatalf("unexpected receipt request: %s %s", req.Method, req.URL)
		}
		raw, _ := json.Marshal(map[string]any{
			"id": 77, "body": r.Payload.Body + "\n\n" + marker(r.ID), "issue_url": returnedIssue,
		})
		return respond(200, string(raw)), nil
	})}}
	if _, err := a.reconcile(t.Context(), connection{}, "fixture", r); err == nil {
		t.Fatal("a matching comment on the reused slug verified the reviewed receipt")
	}
	returnedIssue = canonicalIssue
	if result, err := a.reconcile(t.Context(), connection{}, "fixture", r); err != nil || result.ref != r.Ref {
		t.Fatalf("could not verify the original comment on the renamed repository: %+v (%v)", result, err)
	}
}
