package home

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"continuum/internal/core"
	"continuum/internal/tools"
)

var (
	homeCalendarCheckRE        = regexp.MustCompile(`(?i)\b(check|see|look\s+at|what'?s\s+on|show|view|review)\b.*\b(calendar|schedule|agenda|week|tomorrow|today)\b|\b(calendar|schedule|agenda)\b.*\b(this\s+week|for\s+the\s+week|today|tomorrow)\b`)
	homeTaskUpdateRE           = regexp.MustCompile(`(?i)\b(mark|update|complete|finish|close|block|reopen|dismiss)\b.*\b(task|reminder|item)\b|\b(task|reminder)\b.*\b(as\s+(?:blocked|completed|done|open|dismissed)|blocked|completed|reopened|dismissed)\b`)
	homeTaskCreateRE           = regexp.MustCompile(`(?i)(?:^\s*(?:please\s+|can\s+you\s+|could\s+you\s+)?(?:create|add|make|remind\s+me)\b|\b(?:create|add|make)\s+(?:a|an|another|new)\s+(?:task|reminder|to-?do|item)\b)`)
	homeRememberRE             = regexp.MustCompile(`(?i)\b(?:remember|note|save|record|capture|keep\s+in\s+mind|don'?t\s+forget|prefer|preference)\b`)
	homeRecallQuestionRE       = regexp.MustCompile(`(?i)^\s*(?:what|which|when|where|who|how|did|do|have|are|is)\b.*\?\s*$`)
	homeMemoryRecallQuestionRE = regexp.MustCompile(`(?i)^\s*(?:what|which|when|where|who|how|did|do|have)\b.*\b(?:remember|told\s+you)\b`)
	homeForgetRE               = regexp.MustCompile(`(?i)\b(?:forget|remove|delete|erase|drop|clear|unsave)\b`)
	homeConfirmYesRE           = regexp.MustCompile(`(?i)^(?:yes|yeah|yep|confirm|confirmed|forget\s+it|delete\s+it|remove\s+it|do\s+it|ok|okay|sure|please\s+do)(?:[,\s]+(?:confirm|forget\s+it|delete\s+it|remove\s+it|do\s+it|please|thanks))?[.!]*$`)
	homeConfirmNoRE            = regexp.MustCompile(`(?i)^(?:no|nope|cancel|keep\s+it|never\s*mind|don'?t)(?:[,\s]+(?:keep\s+it|cancel|thanks|please))?[.!]*$`)
	homeNonCodingActionVerbRE  = regexp.MustCompile(`(?i)\b(prepare|create|add|append|prepend|insert|make|save|write|edit|update|change|rename|move|delete|remove|schedule|reserve|book|reschedule|cancel|draft|send|merge|run|fix|forget|complete|close|reopen|approve|reject|set|reset|remind|put|hold|post|comment|reply|respond|organize|mark|block|dismiss|finish|archive)\b|\bfile\s+(?:a|an|the|new)?\s*issue\b`)
	homeCodingActionVerbRE     = regexp.MustCompile(`(?i)\b(review|triage|debug|audit|implement|refactor|inspect|investigate)\b`)
	homeReviseIntentRE         = regexp.MustCompile(`(?i)\b(actually|instead|leave|keep|switch|revise|replace|omit|drop|shorter|longer|earlier|later|extend|shorten)\b`)
	homeSendIntentRE           = regexp.MustCompile(`(?i)\b(send|reply|respond)\b`)
	homeDraftIntentRE          = regexp.MustCompile(`(?i)\b(drafts?|save\s+(?:a|an|the)?\s*(?:gmail\s+|email\s+)?draft|prepare\s+(?:a|an|the)?\s*(?:gmail\s+|email\s+)?draft|write\s+(?:a|an|the)?\s*(?:gmail\s+|email\s+)?draft)\b`)
	homeEmailIntentRE          = regexp.MustCompile(`(?i)\b(email|mail|draft|reply|respond|message|send)\b`)
	homeCalendarIntentRE       = regexp.MustCompile(`(?i)\b(calendar|schedule|event|meeting|appointment|invite|reschedule|book|reserve|slot|session|block\s+time)\b`)
	homeGitHubIntentRE         = regexp.MustCompile(`(?i)\b(github|issue|pr|pull\s+request|comment|repo(?:sitory)?)\b`)
	homeGitHubCommentIntentRE  = regexp.MustCompile(`(?i)\b(comment|reply|respond)\b`)
	homeGitHubUpdateIntentRE   = regexp.MustCompile(`(?i)\b(update|edit|change|rename|retitle|close|reopen|modify)\b`)
	homeGitHubCreateIntentRE   = regexp.MustCompile(`(?i)\b(create|open|file|new)\s+(?:a\s+|an\s+|the\s+)?(?:github\s+)?issue\b`)
	homeCodingIntentRE         = regexp.MustCompile(`(?i)\b(cod(?:e|ing)|repo(?:sitory)?|review|triage|debug|fix|patch|test|implement|refactor|audit|inspect|investigate|bug|pr|pull\s+request|issue|branch|commit)\b`)
	homeSettingsIntentRE       = regexp.MustCompile(`(?i)\b(settings?|preferences?|timezone|time\s+zone|weekday|hours|sync|retention|coding\s+minutes|coding\s+provider|provider)\b`)
	homeEmailAddrRE            = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	homeCalendarIDRE           = regexp.MustCompile(`(?i)\b[a-z0-9._%+#-]+@group\.(?:v\.)?calendar\.google\.com\b`)
	homeCalendarEventIDRE      = regexp.MustCompile(`(?i)\bevent(?:\s+id)?[:#\s]+["'` + "`" + `]?([a-z0-9_-]{16,128})["'` + "`" + `]?`)
	homeRepoIssueRE            = regexp.MustCompile(`\b([A-Za-z0-9_.\-]+/[A-Za-z0-9_.\-]+)#([1-9][0-9]*)\b`)
	homeIssueNumberRE          = regexp.MustCompile(`(?i)(?:\bissue\s+#?|\bpr\s+#?|\bpull\s+request\s+#?|#)([1-9][0-9]*)\b`)
	homeRepoTokenRE            = regexp.MustCompile(`\b([A-Za-z0-9_.\-]+/[A-Za-z0-9_.\-]+)(?:#[0-9]+)?\b`)
	homeURLTokenRE             = regexp.MustCompile(`(?i)\b(?:https?|ssh|git\+ssh)://[^\s<>"{}|\\^` + "`" + `()\[\]]+`)
	homeGitHubHostPathRE       = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_.\-@/])(?:www\.)?github\.com/([A-Za-z0-9_.\-]+)/([A-Za-z0-9_.\-]+)(?:[/?#][^\s<>"{}|\\^` + "`" + `()\[\],]*)?`)
	homeGitHubAPIHostPathRE    = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_.\-@/])api\.github\.com/repos/([A-Za-z0-9_.\-]+)/([A-Za-z0-9_.\-]+)(?:[/?#][^\s<>"{}|\\^` + "`" + `()\[\],]*)?`)
	homeGitHubRawHostPathRE    = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_.\-@/])raw\.githubusercontent\.com/([A-Za-z0-9_.\-]+)/([A-Za-z0-9_.\-]+)(?:[/?#][^\s<>"{}|\\^` + "`" + `()\[\],]*)?`)
	homeReadOnlyQueryRE        = regexp.MustCompile(`(?i)^\s*(?:please\s+|can\s+you\s+|could\s+you\s+)?(?:summarize|explain|read|check|list|find|show|tell|what|which|when|where|who|how|did|do|does|have|has|is|are|was|were)\b`)
	homeWriteVerbRE            = regexp.MustCompile(`(?i)\b(create|add|make|save|write|edit|update|change|rename|move|delete|remove|schedule|book|reschedule|cancel|draft|send|merge|run|fix|forget|complete|close|reopen|approve|reject|set|reset|remind\s+me\s+(?:to|today|tomorrow|tonight|later|at|in|on|this|next|every))\b`)
	homeRememberWriteRE        = regexp.MustCompile(`(?i)^\s*(please\s+)?remember\b|\bremember\s+(that|this|my)\b`)
)

// ExplicitCalendarIDs extracts unique Google Calendar group IDs explicitly written in text.
func ExplicitCalendarIDs(text string) []string {
	matches := homeCalendarIDRE.FindAllString(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		key := strings.ToLower(m)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, m)
	}
	return out
}

// ExplicitCalendarEventIDs extracts unique Google Calendar event IDs explicitly written in text
// after an "event" or "event ID" label. Candidates must contain at least one digit so plain words never match.
func ExplicitCalendarEventIDs(text string) []string {
	matches := homeCalendarEventIDRE.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		id := m[1]
		if !strings.ContainsAny(id, "0123456789") || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// GitHubIssueRef represents an explicit owner/repo#number reference found in user text.
type GitHubIssueRef struct {
	Repository string
	Number     string
}

// ExplicitGitHubIssueRefs extracts explicit owner/repo#number references from text,
// or pairs a single explicit owner/repo slug with explicit issue/PR numbers.
func ExplicitGitHubIssueRefs(text string) []GitHubIssueRef {
	seen := map[string]bool{}
	var out []GitHubIssueRef
	add := func(repo, num string) {
		repo = strings.ToLower(repo)
		if !core.ValidRepo(repo) || !tools.IssueNumberRE.MatchString(num) {
			return
		}
		key := repo + "#" + num
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, GitHubIssueRef{Repository: repo, Number: num})
	}
	for _, m := range homeRepoIssueRE.FindAllStringSubmatch(text, -1) {
		if owner, _, ok := strings.Cut(m[1], "/"); ok && !strings.Contains(owner, ".") {
			add(m[1], m[2])
		}
	}
	if len(out) > 0 {
		return out
	}
	repos := HomeExplicitRepos(text)
	if len(repos) != 1 {
		return nil
	}
	for _, m := range homeIssueNumberRE.FindAllStringSubmatch(text, -1) {
		add(repos[0], m[1])
	}
	return out
}

// ExplicitlyMentionsFilePath reports whether normalized relative path appears as a distinct token in message.
func ExplicitlyMentionsFilePath(message, path string) bool {
	if path == "" || message == "" {
		return false
	}
	isPathChar := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') ||
			b == '/' || b == '_' || b == '-' || b == '.'
	}
	offset := 0
	for {
		idx := strings.Index(message[offset:], path)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(path)
		leftOK := start == 0 || !isPathChar(message[start-1])
		rightOK := end == len(message) || !isPathChar(message[end]) ||
			(message[end] == '.' && (end+1 == len(message) || !isPathChar(message[end+1])))
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

// HomeAllowsWriteCapability reports whether the user message authorizes a write-capable Home action.
func HomeAllowsWriteCapability(use, message string, hasProposal bool, steps []tools.WorkflowStepInput, hasObservations bool) bool {
	prompt := AssistantPrompt(message)
	if recap := ProjectRecapQuestionRE.FindStringSubmatch(prompt); recap != nil {
		prompt = recap[1]
	}
	hasNonCodingVerb := homeNonCodingActionVerbRE.MatchString(prompt)
	hasCodingVerb := homeCodingActionVerbRE.MatchString(prompt) && !CalendarQuestionRE.MatchString(prompt)
	if homeReadOnlyQueryRE.MatchString(prompt) && !hasNonCodingVerb && !hasCodingVerb &&
		!(use == "revise" && hasProposal && homeReviseIntentRE.MatchString(prompt)) {
		return false
	}
	switch use {
	case "task":
		return hasNonCodingVerb || homeTaskCreateRE.MatchString(message) || (!hasObservations && !homeReadOnlyQueryRE.MatchString(prompt))
	case "project_review":
		return hasNonCodingVerb || hasCodingVerb
	case "revise":
		if !hasProposal {
			return false
		}
		if hasNonCodingVerb || homeReviseIntentRE.MatchString(prompt) {
			return true
		}
		return slices.ContainsFunc(steps, func(s tools.WorkflowStepInput) bool { return s.Tool == "coding.run" }) && hasCodingVerb
	case "plan", "run":
		if hasNonCodingVerb {
			return true
		}
		if len(steps) > 0 && !slices.ContainsFunc(steps, func(s tools.WorkflowStepInput) bool { return s.Tool != "coding.run" }) && hasCodingVerb {
			return true
		}
		return !hasObservations && !homeReadOnlyQueryRE.MatchString(prompt)
	}
	return true
}

func homeGitHubNonRepoRoute(segment string) bool {
	switch strings.ToLower(segment) {
	case "about", "account", "advisories", "apps", "blog", "codespaces", "collections",
		"contact", "copilot", "customer-stories", "dashboard", "edu", "enterprise",
		"enterprises", "events", "explore", "features", "gist", "gists", "issues",
		"join", "login", "logout", "marketplace", "new", "notifications", "organizations",
		"orgs", "password_reset", "pricing", "pulls", "readme", "resources", "search",
		"security", "sessions", "settings", "signup", "site", "solutions", "sponsors",
		"support", "team", "topics", "trending", "users", "watching":
		return true
	}
	return false
}

// HomeExplicitRepos extracts owner/repo slugs explicitly referenced in a user prompt.
func HomeExplicitRepos(message string) []string {
	var repos []string
	addRepo := func(slug string) {
		slug = strings.ToLower(strings.TrimSuffix(slug, ".git"))
		if core.ValidRepo(slug) && !slices.Contains(repos, slug) {
			repos = append(repos, slug)
		}
	}
	stripped := homeURLTokenRE.ReplaceAllStringFunc(message, func(raw string) string {
		trimmed := strings.TrimRight(raw, ".,;:!?)'\"]")
		if u, err := url.Parse(trimmed); err == nil {
			host := strings.ToLower(u.Hostname())
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			switch host {
			case "github.com", "www.github.com":
				if len(parts) >= 2 && parts[0] != "" && parts[1] != "" && !homeGitHubNonRepoRoute(parts[0]) {
					addRepo(parts[0] + "/" + parts[1])
				}
			case "api.github.com":
				if len(parts) >= 3 && strings.EqualFold(parts[0], "repos") && parts[1] != "" && parts[2] != "" {
					addRepo(parts[1] + "/" + parts[2])
				}
			case "raw.githubusercontent.com":
				if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
					addRepo(parts[0] + "/" + parts[1])
				}
			}
		}
		return " "
	})
	stripped = homeGitHubHostPathRE.ReplaceAllStringFunc(stripped, func(raw string) string {
		if m := homeGitHubHostPathRE.FindStringSubmatch(strings.TrimRight(raw, ".,;:!?)'\"]")); len(m) == 3 && !homeGitHubNonRepoRoute(m[1]) {
			addRepo(m[1] + "/" + m[2])
		}
		return " "
	})
	stripped = homeGitHubAPIHostPathRE.ReplaceAllStringFunc(stripped, func(raw string) string {
		if m := homeGitHubAPIHostPathRE.FindStringSubmatch(strings.TrimRight(raw, ".,;:!?)'\"]")); len(m) == 3 {
			addRepo(m[1] + "/" + m[2])
		}
		return " "
	})
	stripped = homeGitHubRawHostPathRE.ReplaceAllStringFunc(stripped, func(raw string) string {
		if m := homeGitHubRawHostPathRE.FindStringSubmatch(strings.TrimRight(raw, ".,;:!?)'\"]")); len(m) == 3 {
			addRepo(m[1] + "/" + m[2])
		}
		return " "
	})
	for _, idx := range homeRepoTokenRE.FindAllStringSubmatchIndex(stripped, -1) {
		start, end := idx[0], idx[1]
		if (start > 0 && stripped[start-1] == '/') || (end < len(stripped) && stripped[end] == '/') {
			continue
		}
		slug := strings.ToLower(stripped[idx[2]:idx[3]])
		if owner, _, ok := strings.Cut(slug, "/"); !ok || strings.Contains(owner, ".") {
			continue
		}
		switch strings.ToLower(slug[max(0, strings.LastIndexByte(slug, '.')):]) {
		case ".md", ".markdown", ".txt", ".json", ".csv", ".log", ".go", ".py", ".ts", ".tsx", ".js", ".mjs", ".yaml", ".yml",
			".css", ".scss", ".less", ".html", ".htm", ".sql", ".sh", ".bash", ".zsh", ".rb", ".rs", ".java",
			".c", ".cpp", ".cc", ".h", ".hpp", ".toml", ".lock", ".svg", ".png", ".jpg", ".jpeg", ".gif", ".webp",
			".pdf", ".xml", ".env", ".ini", ".cfg", ".conf", ".jsx", ".vue", ".svelte":
			continue
		}
		addRepo(slug)
	}
	return repos
}

// HomeMatchesThreadProject verifies that candidate does not pivot outside a project-scoped thread.
func (s *Service) HomeMatchesThreadProject(ctx context.Context, owner, candidate, threadProject string) (bool, error) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" || threadProject == "" {
		return true, nil
	}
	if strings.EqualFold(candidate, threadProject) {
		return true, nil
	}
	if !core.UUIDRE.MatchString(threadProject) {
		return false, nil
	}
	if core.UUIDRE.MatchString(candidate) {
		return false, nil
	}
	var matched bool
	if err := s.deps.DB.QueryRow(ctx, `SELECT EXISTS(
 SELECT 1 FROM entities WHERE owner=$1 AND id=$2::uuid AND (lower(name)=lower($3) OR lower(identifier)=lower($3))
)`, owner, threadProject, candidate).Scan(&matched); err != nil {
		return false, err
	}
	if matched {
		return true, nil
	}
	scope, err := s.deps.Memory.ResolveSearchContext(ctx, owner, candidate, "", "")
	if err != nil {
		return false, err
	}
	if len(scope.Projects) == 1 && scope.Projects[0].ID == threadProject {
		return true, nil
	}
	return false, nil
}

// HomeValidateStepAction enforces destination, attendee, repository, and intent guards on proposed actions.
func HomeValidateStepAction(message, tool string, p tools.Action, allowRevise bool, prior ProposalContext) string {
	if core.IsComputerUseTool(tool) {
		return "Browser and desktop automation tools are disabled by the computer-use security gate."
	}
	explicitEmails := homeEmailAddrRE.FindAllString(message, -1)
	explicitRepos := HomeExplicitRepos(message)
	switch tool {
	case "email.send":
		if !(allowRevise && prior.HasSend) && !homeSendIntentRE.MatchString(message) {
			return "Only send email when the user explicitly asks to send one."
		}
		if p.To != "" && ((len(explicitEmails) > 0 && !core.ContainsFold(explicitEmails, p.To) && !(allowRevise && core.ContainsFold(prior.SendRecipients, p.To))) ||
			(allowRevise && len(explicitEmails) == 0 && len(prior.SendRecipients) > 0 && !core.ContainsFold(prior.SendRecipients, p.To))) {
			return "Email recipient must match the destination specified in your request."
		}
	case "email.draft":
		if !(allowRevise && prior.HasDraft) && !homeEmailIntentRE.MatchString(message) {
			return "Only draft email when the user asks to write or draft an email."
		}
		if p.To != "" && ((len(explicitEmails) > 0 && !core.ContainsFold(explicitEmails, p.To) && !(allowRevise && core.ContainsFold(prior.DraftRecipients, p.To))) ||
			(allowRevise && len(explicitEmails) == 0 && len(prior.DraftRecipients) > 0 && !core.ContainsFold(prior.DraftRecipients, p.To))) {
			return "Email recipient must match the destination specified in your request."
		}
	case "calendar.create", "calendar.update", "calendar.delete":
		if allowRevise && !prior.HasCalendar && !homeCalendarIntentRE.MatchString(message) {
			return "Only change calendar events when the user asks to schedule or update an event."
		}
		for _, att := range p.Attendees {
			if !core.ContainsFold(explicitEmails, att) && !(allowRevise && core.ContainsFold(prior.Attendees, att)) {
				return "Calendar attendees must be explicitly named in your request."
			}
		}
	case "github.issue", "github.issue.update", "github.comment":
		if allowRevise && !prior.HasGitHub && !homeGitHubIntentRE.MatchString(message) {
			return "Only update GitHub issues when the user requests a GitHub action."
		}
		if p.Repository != "" && ((len(explicitRepos) > 0 && !core.ContainsFold(explicitRepos, p.Repository) && !(allowRevise && core.ContainsFold(prior.GitHubRepos, p.Repository))) ||
			(allowRevise && len(explicitRepos) == 0 && len(prior.GitHubRepos) > 0 && !core.ContainsFold(prior.GitHubRepos, p.Repository))) {
			return "GitHub repository must match the repository named in your request."
		}
	case "coding.run":
		if !(allowRevise && prior.HasCoding) && !homeCodingIntentRE.MatchString(message) {
			return "Only start a coding run when the user requests coding, review, or triage."
		}
		if p.Repository != "" && ((len(explicitRepos) > 0 && !core.ContainsFold(explicitRepos, p.Repository) && !(allowRevise && core.ContainsFold(prior.CodingRepos, p.Repository))) ||
			(allowRevise && len(explicitRepos) == 0 && len(prior.CodingRepos) > 0 && !core.ContainsFold(prior.CodingRepos, p.Repository))) {
			return "Coding repository must match the repository named in your request."
		}
	case "settings.update":
		if !homeSettingsIntentRE.MatchString(message) {
			return "Only update settings when the user explicitly asks to change those preferences."
		}
	}
	return ""
}

// HomeWriteIntent reports whether message expresses an intent to mutate state rather than read.
func HomeWriteIntent(message string) bool {
	prompt := AssistantPrompt(message)
	if CalendarQuestionRE.MatchString(prompt) {
		return false
	}
	if recap := ProjectRecapQuestionRE.FindStringSubmatch(prompt); recap != nil {
		// The recap wording is read-only. Check the remainder for appended actions.
		prompt = recap[1]
	}
	return homeWriteVerbRE.MatchString(prompt) || homeRememberWriteRE.MatchString(prompt)
}
