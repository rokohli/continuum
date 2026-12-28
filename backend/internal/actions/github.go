package actions

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"continuum/internal/core"
	"continuum/internal/tools"
)

// GitHubActionRepository holds the numeric ID, full slug, and owner ID fetched during repository sealing.
type GitHubActionRepository struct {
	ID       int64
	FullName string `json:"full_name"`
	Owner    struct{ ID int64 }
}

// Marker returns the hidden HTML comment binding a created GitHub issue or comment to a Continuum run ID.
func Marker(id string) string { return "<!-- continuum-action:" + id + " -->" }

// GitHubRepositoryByID returns the canonical numeric-ID GitHub repository endpoint.
func GitHubRepositoryByID(id int64) string {
	return fmt.Sprintf("%s/repositories/%d", GHBase, id)
}

// GitHubActionIssues returns the sealed numeric repository issues endpoint when bound, or the slug endpoint otherwise.
func GitHubActionIssues(p tools.Action) string {
	if p.RepositoryID > 0 {
		return GitHubRepositoryByID(p.RepositoryID) + "/issues"
	}
	return GHBase + "/repos/" + p.Repository + "/issues"
}

// GitHubActionResponse executes an authenticated GitHub HTTP request without following redirects.
func (s *Service) GitHubActionResponse(ctx context.Context, tok, method, endpoint string, input any) (*http.Response, error) {
	req, err := ProviderHTTP(ctx, tok, method, endpoint, input)
	if err != nil {
		return nil, err
	}
	client := *s.deps.Client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client.Do(req)
}

// GitHubActionRequest executes a GitHub API request without following redirects and decodes the JSON response.
func (s *Service) GitHubActionRequest(ctx context.Context, tok, method, endpoint string, input, out any) error {
	res, err := s.GitHubActionResponse(ctx, tok, method, endpoint, input)
	if err != nil {
		return errors.New("GitHub request unavailable")
	}
	defer res.Body.Close()
	return DecodeProviderResponse(res, out)
}

// SealGitHubRepository binds numeric repository and owner IDs onto p after confirming selection and provider identity.
func (s *Service) SealGitHubRepository(ctx context.Context, c core.Connection, p *tools.Action) error {
	p.RepositoryID = 0
	p.RepositoryOwnerID = 0
	if c.Provider != "github" {
		return nil
	}
	if !core.ValidRepo(p.Repository) || !core.ContainsFold(c.Config.Selected, p.Repository) {
		return errors.New("Select the repository in Connections first")
	}
	tok, err := s.deps.AccessToken(ctx, c)
	if err != nil {
		return errors.New("GitHub authorization unavailable")
	}
	var repo GitHubActionRepository
	err = s.GitHubActionRequest(ctx, tok, http.MethodGet, GHBase+"/repos/"+p.Repository, nil, &repo)
	if err != nil || repo.ID <= 0 || repo.Owner.ID <= 0 || !strings.EqualFold(repo.FullName, p.Repository) {
		return errors.New("Could not confirm the selected GitHub repository. Check the repository in Connections.")
	}
	p.RepositoryID = repo.ID
	p.RepositoryOwnerID = repo.Owner.ID
	return nil
}

// GitHubRecoveryCandidate checks whether c retains a connected same-owner GitHub repository match for p.
func GitHubRecoveryCandidate(c core.Connection, p tools.Action) bool {
	if c.Status != "connected" || p.RepositoryID <= 0 || p.RepositoryOwnerID <= 0 || !core.ValidRepo(p.Repository) {
		return false
	}
	owner, _, _ := strings.Cut(p.Repository, "/")
	for _, selected := range c.Config.Selected {
		selectedOwner, _, _ := strings.Cut(selected, "/")
		if core.ValidRepo(selected) && strings.EqualFold(owner, selectedOwner) {
			return true
		}
	}
	return false
}

// GitHubRecoveryRepository verifies the sealed numeric repository ID and owner match,
// safely recognizing an owner-same rename during recovery without following redirects.
func (s *Service) GitHubRecoveryRepository(ctx context.Context, c core.Connection, tok string, p tools.Action, recovering bool) (string, error) {
	if p.RepositoryID <= 0 || p.RepositoryOwnerID <= 0 {
		return "", errors.New("The reviewed action has no GitHub repository identity")
	}
	var repo GitHubActionRepository
	endpoint := GitHubRepositoryByID(p.RepositoryID)
	if err := s.GitHubActionRequest(ctx, tok, http.MethodGet, endpoint, nil, &repo); err != nil {
		return "", err
	}
	canonical := strings.ToLower(repo.FullName)
	owner, _, _ := strings.Cut(p.Repository, "/")
	currentOwner, _, _ := strings.Cut(canonical, "/")
	if repo.ID != p.RepositoryID || repo.Owner.ID != p.RepositoryOwnerID || !core.ValidRepo(canonical) || !strings.EqualFold(owner, currentOwner) ||
		!recovering && !strings.EqualFold(p.Repository, canonical) {
		return "", errors.New("The reviewed GitHub repository changed")
	}
	if core.ContainsFold(c.Config.Selected, canonical) {
		return canonical, nil
	}
	if recovering && core.ContainsFold(c.Config.Selected, p.Repository) {
		res, err := s.GitHubActionResponse(ctx, tok, http.MethodGet, GHBase+"/repos/"+p.Repository, nil)
		if err != nil {
			return "", errors.New("Could not verify the reviewed GitHub repository alias")
		}
		defer res.Body.Close()
		location := res.Header.Get("Location")
		if (res.StatusCode == http.StatusMovedPermanently || res.StatusCode == http.StatusPermanentRedirect) &&
			(location == endpoint || location == GHBase+"/repos/"+canonical) {
			return canonical, nil
		}
	}
	return "", errors.New("The reviewed GitHub repository is no longer selected")
}
