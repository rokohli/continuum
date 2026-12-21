package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

type githubActionRepository struct {
	ID       int64
	FullName string `json:"full_name"`
	Owner    struct{ ID int64 }
}

func githubRepositoryByID(id int64) string {
	return fmt.Sprintf("%s/repositories/%d", ghBase, id)
}

func githubActionIssues(p action) string {
	if p.RepositoryID > 0 {
		return githubRepositoryByID(p.RepositoryID) + "/issues"
	}
	return ghBase + "/repos/" + p.Repository + "/issues"
}

func (a *app) githubActionResponse(ctx context.Context, tok, method, endpoint string, input any) (*http.Response, error) {
	req, err := providerHTTP(ctx, tok, method, endpoint, input)
	if err != nil {
		return nil, err
	}
	client := *a.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client.Do(req)
}

func (a *app) githubActionRequest(ctx context.Context, tok, method, endpoint string, input, out any) error {
	res, err := a.githubActionResponse(ctx, tok, method, endpoint, input)
	if err != nil {
		return errors.New("GitHub request unavailable")
	}
	defer res.Body.Close()
	return decodeProviderResponse(res, out)
}

func (a *app) sealGitHubRepository(ctx context.Context, c connection, p *action) error {
	p.RepositoryID = 0
	p.RepositoryOwnerID = 0
	if c.Provider != "github" {
		return nil
	}
	if !validRepo(p.Repository) || !containsFold(c.Config.Selected, p.Repository) {
		return errors.New("Select the repository in Connections first")
	}
	tok, err := a.access(ctx, c)
	if err != nil {
		return errors.New("GitHub authorization unavailable")
	}
	var repo githubActionRepository
	err = a.githubActionRequest(ctx, tok, http.MethodGet, ghBase+"/repos/"+p.Repository, nil, &repo)
	if err != nil || repo.ID <= 0 || repo.Owner.ID <= 0 || !strings.EqualFold(repo.FullName, p.Repository) {
		return errors.New("Could not confirm the selected GitHub repository. Check the repository in Connections.")
	}
	p.RepositoryID = repo.ID
	p.RepositoryOwnerID = repo.Owner.ID
	return nil
}

func githubRecoveryCandidate(c connection, p action) bool {
	if c.Status != "connected" || p.RepositoryID <= 0 || p.RepositoryOwnerID <= 0 || !validRepo(p.Repository) {
		return false
	}
	owner, _, _ := strings.Cut(p.Repository, "/")
	for _, selected := range c.Config.Selected {
		selectedOwner, _, _ := strings.Cut(selected, "/")
		if validRepo(selected) && strings.EqualFold(owner, selectedOwner) {
			return true
		}
	}
	return false
}

// Only repository metadata is consulted to identify a renamed target. Issue
// requests use the sealed numeric ID and never follow a provider redirect.
func (a *app) githubRecoveryRepository(ctx context.Context, c connection, tok string, p action, recovering bool) (string, error) {
	if p.RepositoryID <= 0 || p.RepositoryOwnerID <= 0 {
		return "", errors.New("The reviewed action has no GitHub repository identity")
	}
	var repo githubActionRepository
	endpoint := githubRepositoryByID(p.RepositoryID)
	if err := a.githubActionRequest(ctx, tok, http.MethodGet, endpoint, nil, &repo); err != nil {
		return "", err
	}
	canonical := strings.ToLower(repo.FullName)
	owner, _, _ := strings.Cut(p.Repository, "/")
	currentOwner, _, _ := strings.Cut(canonical, "/")
	if repo.ID != p.RepositoryID || repo.Owner.ID != p.RepositoryOwnerID || !validRepo(canonical) || !strings.EqualFold(owner, currentOwner) ||
		!recovering && !strings.EqualFold(p.Repository, canonical) {
		return "", errors.New("The reviewed GitHub repository changed")
	}
	if containsFold(c.Config.Selected, canonical) {
		return canonical, nil
	}
	if recovering && containsFold(c.Config.Selected, p.Repository) {
		res, err := a.githubActionResponse(ctx, tok, http.MethodGet, ghBase+"/repos/"+p.Repository, nil)
		if err != nil {
			return "", errors.New("Could not verify the reviewed GitHub repository alias")
		}
		defer res.Body.Close()
		location := res.Header.Get("Location")
		if (res.StatusCode == http.StatusMovedPermanently || res.StatusCode == http.StatusPermanentRedirect) &&
			(location == endpoint || location == ghBase+"/repos/"+canonical) {
			return canonical, nil
		}
	}
	return "", errors.New("The reviewed GitHub repository is no longer selected")
}
