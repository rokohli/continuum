package home

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"continuum/internal/core"
	"continuum/internal/memory"
	"continuum/internal/tools"
)

func TestExplicitCalendarEventIDs(t *testing.T) {
	cases := []struct {
		name string
		msg  string
		want []string
	}{
		{
			name: "plain_event_id",
			msg:  `Update calendar event ab5ae3726b25426bb587975e2ab0b123 on calendar classroom104807362314647421435@group.calendar.google.com.`,
			want: []string{"ab5ae3726b25426bb587975e2ab0b123"},
		},
		{
			name: "labeled_event_id_deduped",
			msg:  `Target event ID: "e88ad9893efa4cea8aa74111cfcec7fc" (again event id: e88ad9893efa4cea8aa74111cfcec7fc).`,
			want: []string{"e88ad9893efa4cea8aa74111cfcec7fc"},
		},
		{
			name: "rejects_plain_word_without_digits",
			msg:  `Update event reschedulingmeetingtomorrow please.`,
			want: nil,
		},
		{
			name: "preserves_ambiguity_when_multiple_ids",
			msg:  `Compare event ab5ae3726b25426bb587975e2ab0b123 and event e88ad9893efa4cea8aa74111cfcec7fc.`,
			want: []string{"ab5ae3726b25426bb587975e2ab0b123", "e88ad9893efa4cea8aa74111cfcec7fc"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExplicitCalendarEventIDs(tc.msg)
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("got[%d]=%q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestExplicitGitHubIssueRefs(t *testing.T) {
	cases := []struct {
		name string
		msg  string
		want []GitHubIssueRef
	}{
		{
			name: "inline_repo_hash_number",
			msg:  `Post a comment on rokohli/continuum#41 saying hello.`,
			want: []GitHubIssueRef{{Repository: "rokohli/continuum", Number: "41"}},
		},
		{
			name: "separate_repo_and_issue_number",
			msg:  `Post a comment on GitHub issue #41 in rokohli/continuum saying: "Hi."`,
			want: []GitHubIssueRef{{Repository: "rokohli/continuum", Number: "41"}},
		},
		{
			name: "multiple_repos_without_hash_is_empty",
			msg:  `Check issue #41 across rokohli/continuum and rokohli/decisioncore.`,
			want: nil,
		},
		{
			name: "multiple_issues_returns_both",
			msg:  `Check issues #41 and #42 in rokohli/continuum.`,
			want: []GitHubIssueRef{{Repository: "rokohli/continuum", Number: "41"}, {Repository: "rokohli/continuum", Number: "42"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExplicitGitHubIssueRefs(tc.msg)
			if len(got) != len(tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("got[%d]=%+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestExplicitlyMentionsFilePath(t *testing.T) {
	if !ExplicitlyMentionsFilePath(`Update continuum-atlas-live/p0-live-test-20261229.md now.`, "continuum-atlas-live/p0-live-test-20261229.md") {
		t.Fatal("expected exact mentioned file path to match")
	}
	if !ExplicitlyMentionsFilePath(`Append a note to continuum-atlas-live/p0-live-test-20261229.md.`, "continuum-atlas-live/p0-live-test-20261229.md") {
		t.Fatal("expected mentioned file path followed by sentence period to match")
	}
	if ExplicitlyMentionsFilePath(`Update other/continuum-atlas-live/p0-live-test-20261229.md`, "continuum-atlas-live/p0-live-test-20261229.md") {
		t.Fatal("expected prefixed path not to match")
	}
	if ExplicitlyMentionsFilePath(`Update continuum-atlas-live/p0-live-test-20261229.md.bak`, "continuum-atlas-live/p0-live-test-20261229.md") {
		t.Fatal("expected suffixed path not to match")
	}
	if ExplicitlyMentionsFilePath(`Update continuum-atlas-live/p0-live-test-20261229.md..`, "continuum-atlas-live/p0-live-test-20261229.md") {
		t.Fatal("expected double-dot suffixed path not to match")
	}
}

func TestHomeErgonomicsDispatch(t *testing.T) {
	ctx := context.Background()
	var (
		lastRun       tools.RunInput
		lastWorkflow  tools.WorkflowInput
		lastOrigin    tools.WorkflowPreparation
		readPaths     []string
		runCalls      int
		workflowCalls int
	)
	svc := New(Deps{
		PlanRun: func(_ context.Context, _ string, in tools.RunInput) (tools.PlanRunResult, *core.ServiceError) {
			runCalls++
			lastRun = in
			return tools.PlanRunResult{Prepared: core.PreparedRecordResult{ID: "11111111-1111-4111-8111-111111111111"}}, nil
		},
		PrepareWorkflow: func(_ context.Context, _ string, in tools.WorkflowInput, origin tools.WorkflowPreparation) (core.PreparedRecordResult, *core.ServiceError) {
			workflowCalls++
			lastWorkflow = in
			lastOrigin = origin
			return core.PreparedRecordResult{ID: "22222222-2222-4222-8222-222222222222"}, nil
		},
		WorkflowConnection: func(_ context.Context, _, provider string) (core.Connection, error) {
			return core.Connection{Provider: provider}, nil
		},
		FileWritable: func(_ core.Connection, p string, _ bool) bool {
			return strings.HasPrefix(p, "notes/")
		},
		ReadApprovedDocument: func(_ context.Context, _, p string) (core.FileSnapshot, int, error) {
			readPaths = append(readPaths, p)
			if p == "notes/missing.md" {
				return core.FileSnapshot{}, 409, errors.New("Document is unavailable or cannot be safely read")
			}
			return core.FileSnapshot{Body: "old", Version: "ver-123"}, 200, nil
		},
	})
	scope := &memory.SearchContext{}

	t.Run("single_step_plan_email_send_bridges_to_run", func(t *testing.T) {
		runCalls, workflowCalls = 0, 0
		_, reply, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Send an email to rohanhuna@gmail.com with subject "Hi" and body "Test".`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{{
				Tool:    "email.send",
				Payload: tools.Action{To: "rohanhuna@gmail.com", Subject: "Hi", Body: "Test"},
			}},
		}, nil, map[string]memory.SearchResult{}, &scope, tools.WorkflowPreparation{ReadVersions: map[string]string{}})
		if problem != "" || reply == nil || reply.Run == "" || runCalls != 1 || workflowCalls != 0 {
			t.Fatalf("expected single-step email.send to bridge to run, got reply=%+v problem=%q runCalls=%d wfCalls=%d", reply, problem, runCalls, workflowCalls)
		}
		if lastRun.Tool != "email.send" {
			t.Fatalf("expected tool email.send, got %q", lastRun.Tool)
		}
	})

	t.Run("multi_step_plan_still_rejects_email_send", func(t *testing.T) {
		runCalls, workflowCalls = 0, 0
		_, _, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Send an email to rohanhuna@gmail.com and create a GitHub issue in rokohli/continuum.`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{
				{Tool: "email.send", Payload: tools.Action{To: "rohanhuna@gmail.com", Subject: "Hi", Body: "Test"}},
				{Tool: "github.issue", Payload: tools.Action{Repository: "rokohli/continuum", Title: "T", Body: "B"}},
			},
		}, nil, map[string]memory.SearchResult{}, &scope, tools.WorkflowPreparation{ReadVersions: map[string]string{}})
		if problem == "" || runCalls != 0 || workflowCalls != 0 {
			t.Fatalf("expected multi-step plan with email.send to fail, got problem=%q runCalls=%d wfCalls=%d", problem, runCalls, workflowCalls)
		}
	})

	t.Run("explicit_send_steers_email_draft_to_email_send", func(t *testing.T) {
		_, _, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Send an email to rohanhuna@gmail.com with subject "Hi" and body "Test".`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{{
				Tool:    "email.draft",
				Payload: tools.Action{To: "rohanhuna@gmail.com", Subject: "Hi", Body: "Test"},
			}},
		}, nil, map[string]memory.SearchResult{}, &scope, tools.WorkflowPreparation{ReadVersions: map[string]string{}})
		if !strings.Contains(problem, "email.send") {
			t.Fatalf("expected steer message mentioning email.send, got %q", problem)
		}
	})

	t.Run("draft_request_still_allows_email_draft", func(t *testing.T) {
		workflowCalls = 0
		_, reply, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Draft an email to rohanhuna@gmail.com with subject "Hi" and body "Test".`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{{
				Tool:    "email.draft",
				Payload: tools.Action{To: "rohanhuna@gmail.com", Subject: "Hi", Body: "Test"},
			}},
		}, nil, map[string]memory.SearchResult{}, &scope, tools.WorkflowPreparation{ReadVersions: map[string]string{}})
		if problem != "" || reply == nil || reply.Workflow == "" || workflowCalls != 1 {
			t.Fatalf("expected draft request to allow email.draft, got reply=%+v problem=%q wfCalls=%d", reply, problem, workflowCalls)
		}
	})

	t.Run("explicit_comment_steers_issue_create_to_github_comment", func(t *testing.T) {
		_, _, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Post a comment on GitHub issue #41 in rokohli/continuum saying "Proposal only".`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{{
				Tool:    "github.issue",
				Payload: tools.Action{Repository: "rokohli/continuum", Title: "41", Body: "Proposal only"},
			}},
		}, nil, map[string]memory.SearchResult{}, &scope, tools.WorkflowPreparation{ReadVersions: map[string]string{}})
		if !strings.Contains(problem, "github.comment") {
			t.Fatalf("expected steer message mentioning github.comment, got %q", problem)
		}
	})

	t.Run("explicit_comment_steers_issue_update_to_github_comment", func(t *testing.T) {
		_, _, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Post a comment on GitHub issue #41 in rokohli/continuum saying "Proposal only".`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{{
				Tool:    "github.issue.update",
				Payload: tools.Action{Repository: "rokohli/continuum", Number: "41", Title: "Proposal only"},
			}},
		}, nil, map[string]memory.SearchResult{}, &scope, tools.WorkflowPreparation{ReadVersions: map[string]string{}})
		if !strings.Contains(problem, "github.comment") {
			t.Fatalf("expected steer message mentioning github.comment, got %q", problem)
		}
	})

	t.Run("issue_update_request_still_allows_github_issue_update", func(t *testing.T) {
		workflowCalls = 0
		_, reply, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Close GitHub issue #41 in rokohli/continuum.`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{{
				Tool:    "github.issue.update",
				Payload: tools.Action{Status: "closed"},
			}},
		}, nil, map[string]memory.SearchResult{}, &scope, tools.WorkflowPreparation{ReadVersions: map[string]string{}})
		if problem != "" || reply == nil || workflowCalls != 1 {
			t.Fatalf("expected close request to allow github.issue.update, got reply=%+v problem=%q", reply, problem)
		}
		if lastWorkflow.Steps[0].Payload.Repository != "rokohli/continuum" || lastWorkflow.Steps[0].Payload.Number != "41" {
			t.Fatalf("expected backfilled rokohli/continuum#41, got %+v", lastWorkflow.Steps[0].Payload)
		}
	})

	t.Run("github_comment_normalizes_url_issue_prefix_and_short_repo", func(t *testing.T) {
		runCalls = 0
		_, reply, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Post a comment on GitHub issue #41 in rokohli/continuum saying "Looks good".`,
		}, nil, Choice{
			Use:     "run",
			Tool:    "github.comment",
			Payload: tools.Action{Repository: "continuum", Number: "issue #41", Body: "Looks good"},
		}, nil, map[string]memory.SearchResult{}, &scope, tools.WorkflowPreparation{ReadVersions: map[string]string{}})
		if problem != "" || reply == nil || runCalls != 1 {
			t.Fatalf("expected normalized github.comment to succeed, got reply=%+v problem=%q", reply, problem)
		}
		if lastRun.Payload.Repository != "rokohli/continuum" || lastRun.Payload.Number != "41" {
			t.Fatalf("expected rokohli/continuum#41, got %+v", lastRun.Payload)
		}
	})

	t.Run("github_comment_normalizes_hash_prefix_and_inline_repo_number", func(t *testing.T) {
		runCalls = 0
		_, reply, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Post a comment on GitHub issue #41 in rokohli/continuum saying "Looks good".`,
		}, nil, Choice{
			Use:     "run",
			Tool:    "github.comment",
			Payload: tools.Action{Repository: "rokohli/continuum#41", Number: "#41", Body: "Looks good"},
		}, nil, map[string]memory.SearchResult{}, &scope, tools.WorkflowPreparation{ReadVersions: map[string]string{}})
		if problem != "" || reply == nil || runCalls != 1 {
			t.Fatalf("expected normalized github.comment to succeed, got reply=%+v problem=%q", reply, problem)
		}
		if lastRun.Payload.Repository != "rokohli/continuum" || lastRun.Payload.Number != "41" {
			t.Fatalf("expected normalized rokohli/continuum#41, got %+v", lastRun.Payload)
		}
	})

	t.Run("github_comment_backfills_explicit_repo_and_number", func(t *testing.T) {
		runCalls = 0
		_, reply, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Post a comment on GitHub issue #41 in rokohli/continuum saying "Looks good".`,
		}, nil, Choice{
			Use:     "run",
			Tool:    "github.comment",
			Payload: tools.Action{Body: "Looks good"},
		}, nil, map[string]memory.SearchResult{}, &scope, tools.WorkflowPreparation{ReadVersions: map[string]string{}})
		if problem != "" || reply == nil || runCalls != 1 {
			t.Fatalf("expected github.comment backfill to succeed, got reply=%+v problem=%q", reply, problem)
		}
		if lastRun.Payload.Repository != "rokohli/continuum" || lastRun.Payload.Number != "41" {
			t.Fatalf("expected backfilled rokohli/continuum#41, got %+v", lastRun.Payload)
		}
	})

	t.Run("calendar_update_backfills_explicit_event_id_and_calendar", func(t *testing.T) {
		workflowCalls = 0
		_, reply, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Update calendar event ab5ae3726b25426bb587975e2ab0b123 on calendar classroom104807362314647421435@group.calendar.google.com.`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{{
				Tool:    "calendar.update",
				Payload: tools.Action{Body: "Updated"},
			}},
		}, nil, map[string]memory.SearchResult{}, &scope, tools.WorkflowPreparation{ReadVersions: map[string]string{}})
		if problem != "" || reply == nil || workflowCalls != 1 {
			t.Fatalf("expected calendar.update backfill to succeed, got reply=%+v problem=%q", reply, problem)
		}
		got := lastWorkflow.Steps[0].Payload
		if got.EventID != "ab5ae3726b25426bb587975e2ab0b123" || got.Calendar != "classroom104807362314647421435@group.calendar.google.com" {
			t.Fatalf("unexpected calendar backfill: %+v", got)
		}
	})

	t.Run("file_edit_auto_reads_and_returns_body_before_preparing", func(t *testing.T) {
		readPaths, workflowCalls = nil, 0
		origin := tools.WorkflowPreparation{ReadVersions: map[string]string{}}
		res, reply, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Append "- Review PR #42" to notes/plan.md.`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{{
				Tool:    "file.edit",
				Payload: tools.Action{File: &tools.FileAction{Path: "notes/plan.md"}, Body: "- Review PR #42"},
			}},
		}, nil, map[string]memory.SearchResult{}, &scope, origin)
		if problem != "" || reply != nil || workflowCalls != 0 {
			t.Fatalf("expected auto pre-read to return body without preparing, got res=%+v reply=%+v problem=%q wf=%d", res, reply, problem, workflowCalls)
		}
		obs, ok := res.(map[string]string)
		if !ok || obs["path"] != "notes/plan.md" || obs["body"] != "old" || !strings.Contains(obs["message"], "preserve unrelated existing content") {
			t.Fatalf("expected auto-read observation with path/body/message, got %#v", res)
		}
		if len(readPaths) != 1 || readPaths[0] != "notes/plan.md" || origin.ReadVersions["notes/plan.md"] != "ver-123" {
			t.Fatalf("expected notes/plan.md auto-read ver-123, got paths=%v versions=%v", readPaths, origin.ReadVersions)
		}
		// Second turn with the existing content preserved prepares the workflow.
		_, reply, problem = svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Append "- Review PR #42" to notes/plan.md.`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{{
				Tool:    "file.edit",
				Payload: tools.Action{File: &tools.FileAction{Path: "notes/plan.md"}, Body: "old\n- Review PR #42"},
			}},
		}, nil, map[string]memory.SearchResult{}, &scope, origin)
		if problem != "" || reply == nil || workflowCalls != 1 {
			t.Fatalf("expected second turn after auto-read to prepare workflow, got reply=%+v problem=%q wf=%d", reply, problem, workflowCalls)
		}
		if len(readPaths) != 1 || lastOrigin.ReadVersions["notes/plan.md"] != "ver-123" || lastWorkflow.Steps[0].Payload.Body != "old\n- Review PR #42" {
			t.Fatalf("unexpected prepared workflow after auto-read: reads=%v versions=%v body=%q", readPaths, lastOrigin.ReadVersions, lastWorkflow.Steps[0].Payload.Body)
		}
	})

	t.Run("file_replace_auto_reads_and_returns_body_before_preparing", func(t *testing.T) {
		readPaths, workflowCalls = nil, 0
		origin := tools.WorkflowPreparation{ReadVersions: map[string]string{}}
		res, reply, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Update notes/plan.md to replace the draft line.`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{{
				Tool:    "file.replace",
				Payload: tools.Action{File: &tools.FileAction{Path: "notes/plan.md"}, Body: "updated"},
			}},
		}, nil, map[string]memory.SearchResult{}, &scope, origin)
		if problem != "" || reply != nil || workflowCalls != 0 {
			t.Fatalf("expected file.replace auto pre-read to return body without preparing, got res=%+v reply=%+v problem=%q wf=%d", res, reply, problem, workflowCalls)
		}
		obs, ok := res.(map[string]string)
		if !ok || obs["path"] != "notes/plan.md" || obs["body"] != "old" {
			t.Fatalf("expected auto-read observation with path/body, got %#v", res)
		}
	})

	t.Run("file_edit_multi_step_failure_does_not_record_read_version", func(t *testing.T) {
		readPaths, workflowCalls = nil, 0
		origin := tools.WorkflowPreparation{ReadVersions: map[string]string{}}
		_, _, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Update notes/plan.md and update the other notes.`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{
				{Tool: "file.edit", Payload: tools.Action{File: &tools.FileAction{Path: "notes/plan.md"}, Body: "v2"}},
				{Tool: "file.edit", Payload: tools.Action{File: &tools.FileAction{Path: "notes/secret.md"}, Body: "v2"}},
			},
		}, nil, map[string]memory.SearchResult{}, &scope, origin)
		if !strings.Contains(problem, "Call read on notes/secret.md first") || workflowCalls != 0 {
			t.Fatalf("expected failure on unmentioned second file, got problem=%q wf=%d", problem, workflowCalls)
		}
		if origin.ReadVersions["notes/plan.md"] != "" {
			t.Fatalf("expected ReadVersions not to be mutated when a later step fails, got %v", origin.ReadVersions)
		}
	})

	t.Run("file_edit_auto_reads_multiple_mentioned_files_once_each", func(t *testing.T) {
		readPaths, workflowCalls = nil, 0
		origin := tools.WorkflowPreparation{ReadVersions: map[string]string{}}
		res, reply, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Update notes/a.md and notes/b.md.`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{
				{Tool: "file.edit", Payload: tools.Action{File: &tools.FileAction{Path: "notes/a.md"}, Body: "a2"}},
				{Tool: "file.edit", Payload: tools.Action{File: &tools.FileAction{Path: "notes/a.md"}, Body: "a3"}},
				{Tool: "file.edit", Payload: tools.Action{File: &tools.FileAction{Path: "notes/b.md"}, Body: "b2"}},
			},
		}, nil, map[string]memory.SearchResult{}, &scope, origin)
		if problem != "" || reply != nil || workflowCalls != 0 {
			t.Fatalf("expected multi-file auto-read observation, got res=%#v reply=%+v problem=%q wf=%d", res, reply, problem, workflowCalls)
		}
		obs, ok := res.(map[string]any)
		files, okFiles := obs["files"].([]map[string]string)
		if !ok || !okFiles || len(files) != 2 || len(readPaths) != 2 {
			t.Fatalf("expected 2 deduplicated auto-read files, got obs=%#v readPaths=%v", res, readPaths)
		}
		if origin.ReadVersions["notes/a.md"] != "ver-123" || origin.ReadVersions["notes/b.md"] != "ver-123" {
			t.Fatalf("expected both ReadVersions recorded, got %v", origin.ReadVersions)
		}
	})

	t.Run("file_rename_auto_reads_version_and_prepares_directly", func(t *testing.T) {
		readPaths, workflowCalls = nil, 0
		origin := tools.WorkflowPreparation{ReadVersions: map[string]string{}}
		_, reply, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Rename notes/plan.md to notes/archive-plan.md.`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{{
				Tool:    "file.rename",
				Payload: tools.Action{File: &tools.FileAction{Path: "notes/plan.md", Destination: "notes/archive-plan.md"}},
			}},
		}, nil, map[string]memory.SearchResult{}, &scope, origin)
		if problem != "" || reply == nil || workflowCalls != 1 {
			t.Fatalf("expected file.rename to auto-read version and prepare directly, got reply=%+v problem=%q wf=%d", reply, problem, workflowCalls)
		}
		if len(readPaths) != 1 || readPaths[0] != "notes/plan.md" || lastOrigin.ReadVersions["notes/plan.md"] != "ver-123" {
			t.Fatalf("unexpected rename auto-read state: paths=%v versions=%v", readPaths, lastOrigin.ReadVersions)
		}
	})

	t.Run("github_comment_does_not_backfill_number_for_mismatched_repo", func(t *testing.T) {
		runCalls = 0
		_, _, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Comment on acme/frontend#41 about the changes in acme/backend.`,
		}, nil, Choice{
			Use:     "run",
			Tool:    "github.comment",
			Payload: tools.Action{Repository: "acme/backend", Body: "Follow-up"},
		}, nil, map[string]memory.SearchResult{}, &scope, tools.WorkflowPreparation{ReadVersions: map[string]string{}})
		if !strings.Contains(problem, `Invalid GitHub issue number ""`) || runCalls != 0 {
			t.Fatalf("expected mismatched repo not to receive #41, got problem=%q runCalls=%d", problem, runCalls)
		}
	})

	t.Run("github_issue_update_does_not_backfill_number_for_mismatched_repo", func(t *testing.T) {
		workflowCalls = 0
		_, reply, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Close acme/frontend#41 after checking acme/backend.`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{{
				Tool:    "github.issue.update",
				Payload: tools.Action{Repository: "acme/backend", Status: "closed"},
			}},
		}, nil, map[string]memory.SearchResult{}, &scope, tools.WorkflowPreparation{ReadVersions: map[string]string{}})
		if problem != "" || reply == nil || workflowCalls != 1 {
			t.Fatalf("expected stub PrepareWorkflow call, got reply=%+v problem=%q", reply, problem)
		}
		got := lastWorkflow.Steps[0].Payload
		if got.Repository != "acme/backend" || got.Number != "" {
			t.Fatalf("expected mismatched repo not to receive #41, got %+v", got)
		}
	})

	t.Run("github_issue_update_normalizes_inline_ref_and_short_repo", func(t *testing.T) {
		workflowCalls = 0
		_, reply, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Close acme/frontend#41 after checking acme/backend.`,
		}, nil, Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{{
				Tool:    "github.issue.update",
				Payload: tools.Action{Repository: "frontend", Status: "closed"},
			}},
		}, nil, map[string]memory.SearchResult{}, &scope, tools.WorkflowPreparation{ReadVersions: map[string]string{}})
		if problem != "" || reply == nil || workflowCalls != 1 {
			t.Fatalf("expected short repo match to succeed, got reply=%+v problem=%q", reply, problem)
		}
		got := lastWorkflow.Steps[0].Payload
		if got.Repository != "acme/frontend" || got.Number != "41" {
			t.Fatalf("expected acme/frontend#41, got %+v", got)
		}
	})

	t.Run("file_edit_does_not_auto_read_unmentioned_file", func(t *testing.T) {
		readPaths, workflowCalls = nil, 0
		_, _, problem := svc.HomeUse(ctx, "owner", core.Settings{}, Input{
			Message: `Update the project notes to say "v2".`,
		}, json.RawMessage("null"), Choice{
			Use: "plan",
			Steps: []tools.WorkflowStepInput{{
				Tool:    "file.edit",
				Payload: tools.Action{File: &tools.FileAction{Path: "notes/secret.md"}, Body: "v2"},
			}},
		}, nil, map[string]memory.SearchResult{}, &scope, tools.WorkflowPreparation{ReadVersions: map[string]string{}})
		if !strings.Contains(problem, "Call read on notes/secret.md first") || len(readPaths) != 0 || workflowCalls != 0 {
			t.Fatalf("expected unmentioned file to still require explicit read, got problem=%q reads=%v wf=%d", problem, readPaths, workflowCalls)
		}
	})
}
