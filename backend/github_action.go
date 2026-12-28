package main

import (
	"context"
	"net/http"

	"continuum/internal/actions"
)

type githubActionRepository = actions.GitHubActionRepository

func githubRepositoryByID(id int64) string { return actions.GitHubRepositoryByID(id) }
func githubActionIssues(p action) string   { return actions.GitHubActionIssues(p) }

func (a *app) githubActionResponse(ctx context.Context, tok, method, endpoint string, input any) (*http.Response, error) {
	return a.actions().GitHubActionResponse(ctx, tok, method, endpoint, input)
}

func (a *app) githubActionRequest(ctx context.Context, tok, method, endpoint string, input, out any) error {
	return a.actions().GitHubActionRequest(ctx, tok, method, endpoint, input, out)
}

func (a *app) sealGitHubRepository(ctx context.Context, c connection, p *action) error {
	return a.actions().SealGitHubRepository(ctx, c, p)
}

func githubRecoveryCandidate(c connection, p action) bool {
	return actions.GitHubRecoveryCandidate(c, p)
}

func (a *app) githubRecoveryRepository(ctx context.Context, c connection, tok string, p action, recovering bool) (string, error) {
	return a.actions().GitHubRecoveryRepository(ctx, c, tok, p, recovering)
}
