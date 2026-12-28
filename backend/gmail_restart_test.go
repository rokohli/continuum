package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var restartMail = action{To: "recipient@example.test", Subject: "Résumé follow-up", Body: "First line\nSecond line"}

func sentMailFixture(r runRecord) gmailMessage {
	m := gmailMessage{Id: "provider-id", ThreadId: "sent-thread", LabelIds: []string{"SENT"}}
	m.Payload = gmailPart{MimeType: "text/plain", Headers: []gmailHeader{
		{Name: "To", Value: r.Payload.To}, {Name: "Subject", Value: mime.QEncoding.Encode("utf-8", r.Payload.Subject)}, {Name: "Message-ID", Value: mailKey(r.ID)},
	}}
	if r.Payload.ReplyTo != "" {
		m.Payload.Headers = append(m.Payload.Headers, gmailHeader{Name: "In-Reply-To", Value: r.Payload.ReplyTo}, gmailHeader{Name: "References", Value: r.Payload.ReplyTo})
	}
	m.Payload.Body.Data = base64.RawURLEncoding.EncodeToString([]byte(r.Payload.Body))
	return m
}

func TestGmailSentChecksApprovedFields(t *testing.T) {
	r := runRecord{ID: "run-id", Payload: restartMail}
	r.Payload.Thread, r.Payload.ReplyTo = "sent-thread", "<original@example.test>"
	if !matchesSentMail(sentMailFixture(r), r) {
		t.Fatal("the full approved message should match")
	}
	for _, item := range []struct {
		name   string
		mutate func(*gmailMessage)
	}{
		{"recipient", func(m *gmailMessage) { m.Payload.Headers[0].Value = "someone@example.test" }},
		{"subject", func(m *gmailMessage) { m.Payload.Headers[1].Value = "Changed subject" }},
		{"message identity", func(m *gmailMessage) { m.Payload.Headers[2].Value = "<different@example.test>" }},
		{"reply target", func(m *gmailMessage) { m.Payload.Headers[3].Value = "<different@example.test>" }},
		{"references", func(m *gmailMessage) { m.Payload.Headers[4].Value = "<different@example.test>" }},
		{"extra recipient", func(m *gmailMessage) {
			m.Payload.Headers = append(m.Payload.Headers, gmailHeader{Name: "Bcc", Value: "someone@example.test"})
		}},
		{"duplicate recipient header", func(m *gmailMessage) { m.Payload.Headers = append(m.Payload.Headers, gmailHeader{Name: "TO", Value: r.Payload.To}) }},
		{"thread", func(m *gmailMessage) { m.ThreadId = "different-thread" }},
		{"body", func(m *gmailMessage) {
			m.Payload.Body.Data = base64.RawURLEncoding.EncodeToString([]byte("Changed body"))
		}},
		{"attachment", func(m *gmailMessage) { m.Payload.Body.AttachmentId = "attachment" }},
	} {
		t.Run(item.name, func(t *testing.T) {
			message := sentMailFixture(r)
			item.mutate(&message)
			if matchesSentMail(message, r) {
				t.Fatal("changed message matched the approved payload")
			}
		})
	}
}

func TestGmailRecoversAfterWorkerProcessExit(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	ctx := t.Context()
	credential, _ := json.Marshal(token{Access: "fixture"})
	var connection string
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,credential,scopes,account)
 VALUES($1,'gmail',$2,$3,'owner@example.test') RETURNING id`, owner.owner, a.seal(credential, owner.owner+":gmail"), gmailRead+" "+gmailSend).Scan(&connection); err != nil {
		t.Fatal(err)
	}
	var run struct{ ID, Hash string }
	owner.call("POST", "runs", map[string]any{"tool": "email.send", "connection": connection, "payload": restartMail}, 201, &run)
	owner.call("POST", "runs/"+run.ID+"/approve", map[string]string{"hash": run.Hash}, 200, nil)
	stateFile := filepath.Join(t.TempDir(), "sent.json")
	work := func(phase string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestGmailRestartWorkerProcess$")
		cmd.Env = append(os.Environ(), "CONTINUUM_RESTART_TEST_PHASE="+phase, "CONTINUUM_RESTART_TEST_RUN="+run.ID, "CONTINUUM_RESTART_TEST_RECEIPT="+stateFile)
		return cmd.CombinedOutput()
	}
	output, err := work("write")
	var exited *exec.ExitError
	if !errors.As(err, &exited) || exited.ExitCode() != 75 {
		t.Fatalf("first worker did not exit immediately after the accepted send: %v %s", err, output)
	}
	var result struct {
		State       string
		ProviderRef string `json:"provider_ref"`
	}
	owner.call("GET", "runs/"+run.ID, nil, 200, &result)
	if result.State != "executing" || result.ProviderRef != "" {
		t.Fatalf("worker exit should leave an executing run without a receipt: %+v", result)
	}
	if _, err := a.db.Exec(ctx, `UPDATE jobs SET lease_until=now()-interval '1 second' WHERE owner=$1 AND target=$2 AND active`, owner.owner, run.ID); err != nil {
		t.Fatal(err)
	}
	if output, err = work("read"); err != nil {
		t.Fatalf("replacement worker failed: %v %s", err, output)
	}
	owner.call("GET", "runs/"+run.ID, nil, 200, &result)
	if result.State != "verified" || result.ProviderRef != "provider-id" {
		t.Fatalf("replacement worker did not verify the original send: %+v", result)
	}
}

func TestGmailRestartWorkerProcess(t *testing.T) {
	phase := os.Getenv("CONTINUUM_RESTART_TEST_PHASE")
	if phase == "" {
		return
	}
	run := runRecord{ID: os.Getenv("CONTINUUM_RESTART_TEST_RUN"), Payload: restartMail}
	path := os.Getenv("CONTINUUM_RESTART_TEST_RECEIPT")
	a := fixtureApp(t)
	a.client.Transport = transport(func(req *http.Request) (*http.Response, error) {
		switch {
		case phase == "write" && req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/messages/send"):
			var payload struct{ Raw string }
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil || payload.Raw != gmailWire(run.Payload, run.ID) {
				t.Fatalf("unexpected Gmail write: %v", err)
			}
			f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.NewEncoder(f).Encode(sentMailFixture(run)); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			os.Exit(75)
		case phase == "read" && req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/messages"):
			if !strings.Contains(req.URL.Query().Get("q"), strings.Trim(mailKey(run.ID), "<>")) {
				t.Fatal("replacement worker did not look up the original message ID")
			}
			return respond(200, `{"messages":[{"id":"provider-id"}]}`), nil
		case phase == "read" && req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/messages/provider-id"):
			if req.URL.Query().Get("format") != "full" {
				t.Fatal("replacement worker did not request the full message")
			}
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			return respond(200, string(body)), nil
		}
		t.Fatalf("unexpected provider request in worker %s: %s %s", phase, req.Method, req.URL.Path)
		return nil, fmt.Errorf("unexpected provider request")
	})
	if err := a.workOne(t.Context()); err != nil {
		t.Fatal(err)
	}
}
