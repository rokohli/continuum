package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	evidenceStop      = " a an the i my me we our you your s user users what when which where how who why do did does is are was were be have has had it this that these those really still about for of with in by as to on from and or more most please tell show compare across both versus source sources email calendar file files chatgpt claude conversation document documentation project notes note decisions decision decide decided choose chose chosen choice choices use uses used made final current previously originally change changed disagree disagreeing conflict conflicting confirmation confirmed closed closure commitment proposed proposal rejected history discussed quote quoted example say said status remember remembered save saved ask asked told captured "
	questionParts     = regexp.MustCompile(`(?i)\b(?:and|also)\s+(what|which|where|when|who|how|did|is|was)\b`)
	sentenceParts     = regexp.MustCompile(`[^\n]+?(?:[.!?](?:[[:space:]]|$)|$)`)
	quoteIntent       = regexp.MustCompile(`(?i)\b(?:quoted?|quotation|hypothetical|example|assistant suggest(?:ed|ion)?|propos(?:al|ed|e)|reject(?:ed|ion)?)\b`)
	quoteMarker       = regexp.MustCompile(`(?i)^\s*(?:>|["“]|(?:example|hypothetical|quote|quotation)\s*:)|\b(?:fictional|hypothetical|for example|suppose|imagine|pretend(?:ing)?)\b`)
	proposalMarker    = regexp.MustCompile(`(?i)\b(?:suggest(?:ed|ion)?|recommend(?:ed|ation)?|propos(?:al|ed)|consider(?:ed|ing)?|might|maybe|could|should|would|tentative|draft|if)\b`)
	noValue           = regexp.MustCompile(`(?i)\b(?:unknown|not (?:specified|documented|known|available|recorded|confirmed|assigned|provided|decided|approved)|to be determined|tbd|n/?a|redacted|placeholder|no (?:decision|date|owner|approval))\b`)
	rejection         = regexp.MustCompile(`(?i)\b(?:rejected|declined|ruled out|did not (?:approve|decide|choose)|not approved)\b`)
	historyIntent     = regexp.MustCompile(`(?i)\b(?:history|historical|used to|original(?:ly)?|prior|previous(?:ly)?|before|after|chang(?:e|ed)|reversal|rollback|superseded)\b`)
	decisionIntent    = regexp.MustCompile(`(?i)\b(?:decid\w*|decision|approv\w*|cho(?:se|ose|sen)|agreed|final)\b`)
	dateIntent        = regexp.MustCompile(`(?i)^(?:when|(?:on )?what date|what day)\b`)
	dateValue         = regexp.MustCompile(`(?i)\b(?:\d{4}-\d{2}-\d{2}|(?:jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|jun(?:e)?|jul(?:y)?|aug(?:ust)?|sep(?:tember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\s+\d{1,2})\b`)
	actorIntent       = regexp.MustCompile(`(?i)\b(?:did i|have i|did we|have we|my decision|our decision|i (?:decide|approve|choose|agree))\b`)
	openWorkIntent    = regexp.MustCompile(`(?i)\b(?:unfinished|still open|outstanding|still need)\b`)
	lookupIntent      = regexp.MustCompile(`(?i)^(?:find|search for|show (?:me )?(?:the|my)|which (?:sources|documents|files|conversations))\b`)
	secretValueIntent = regexp.MustCompile(`(?i)^(?:what|which)\b.*\b(?:pin|passcode|access code)\b`)
	numberValue       = regexp.MustCompile(`\b\d{3,}\b`)
	dateQuestion      = regexp.MustCompile(`(?i)\b(?:when|what date|what day)\b`)
	historicalMarker  = regexp.MustCompile(`(?i)^(?:historical|archived|superseded)\b|\b(?:was superseded|no longer in use|was abandoned)\b`)
)

// Preserve the attribution of examples written as a standalone heading and paragraph.
var exampleBlock = regexp.MustCompile(`(?im)^[[:blank:]]*(?:[-*#]+[[:blank:]]*)?(?:example|hypothetical|quotation|quote)[[:blank:]]*:[[:blank:]]*\n[[:blank:]]*\S[^\n]*(?:\n[[:blank:]]*\S[^\n]*)*`)

var comparisonConflict = regexp.MustCompile(`(?i)\b(?:disagree\w*|contradict\w*|conflict\w*)\b`)
var datedDiscussion = regexp.MustCompile(`(?i)^what did (.+?\b(?:discussion|conversation|chat)) say about (.+?)[?.!]?$`)
var discussionTopics = regexp.MustCompile(`(?i)\s+and\s+`)

var comparisonSources = []struct {
	provider string
	mention  *regexp.Regexp
}{
	{"gmail", regexp.MustCompile(`(?i)\b(?:e-?mail|gmail)s?\b`)},
	{"calendar", regexp.MustCompile(`(?i)\bcalendars?\b`)},
	{"files", regexp.MustCompile(`(?i)\b(?:files?|project notes)\b`)},
	{"claude-code", regexp.MustCompile(`(?i)\bclaude[- ]code\b`)},
	{"claude", regexp.MustCompile(`(?i)\bclaude\b`)},
	{"codex", regexp.MustCompile(`(?i)\bcodex\b`)},
	{"cursor", regexp.MustCompile(`(?i)\b(?:cursor|grok\s+build)\b`)},
	{"chatgpt", regexp.MustCompile(`(?i)\bchatgpt\b`)},
	{"github", regexp.MustCompile(`(?i)\bgithub\b`)},
}

func comparisonProviders(question string) []string {
	var providers []string
	if sourceComparison.MatchString(strings.ToLower(question)) {
		cleaned := regexp.MustCompile(`(?i)\bclaude[- ]code\b`).ReplaceAllString(question, " ")
		for _, source := range comparisonSources {
			text := question
			if source.provider == "claude" {
				text = cleaned
			}
			if source.mention.MatchString(text) {
				providers = append(providers, source.provider)
			}
		}
	}
	return providers
}

func openIssueQuestion(question string) bool {
	parts := tokens(question)
	return openWorkIntent.MatchString(question) && (slices.Contains(parts, "issues") || slices.Contains(parts, "issue"))
}

func evidenceTerm(s string) string {
	if len(s) > 5 && strings.HasSuffix(s, "ies") {
		return strings.TrimSuffix(s, "ies") + "y"
	}
	for _, suffix := range []string{"ing", "ed", "s"} {
		if len(s) > len(suffix)+3 && strings.HasSuffix(s, suffix) && !strings.HasSuffix(s, "ss") {
			return strings.TrimSuffix(s, suffix)
		}
	}
	return s
}

func evidenceTerms(text string, projectTerms []string) []string {
	var result []string
	for _, term := range tokens(text) {
		if strings.Contains(evidenceStop, " "+term+" ") || slices.Contains(projectTerms, term) {
			continue
		}
		term = evidenceTerm(term)
		if !slices.Contains(result, term) {
			result = append(result, term)
		}
	}
	return result
}

func includesTerms(text string, terms []string) bool {
	present := evidenceTerms(text, nil)
	for _, term := range terms {
		if !slices.Contains(present, term) {
			return false
		}
	}
	return true
}

type evidenceSpan struct {
	Text     string `json:"text"`
	Category string `json:"category"`
	part     int
	state    string
}

type searchEvidence struct {
	Status    string         `json:"status"`
	Answer    string         `json:"answer"`
	Citations []searchResult `json:"citations"`
}

type discussionQuery struct{ date, topics string }

func parseDatedDiscussion(question string, scope searchContext) discussionQuery {
	match := datedDiscussion.FindStringSubmatch(question)
	if match == nil || scope.Ambiguous || len(scope.Projects) != 1 {
		return discussionQuery{}
	}
	return discussionQuery{date: dateValue.FindString(match[1]), topics: match[2]}
}

// The date scopes the attributed source. Separate sentences can cover different topics.
func (query discussionQuery) assess(scope searchContext, hits []searchResult, zone string) searchEvidence {
	date := query.date
	loc, err := time.LoadLocation(zone)
	if err != nil {
		loc = time.UTC
	}
	var evidence []string
	result := searchEvidence{Status: "attributed", Citations: []searchResult{}}
	for _, topic := range discussionTopics.Split(query.topics, 4) {
		terms := evidenceTerms(topic, scope.terms)
		terms = slices.DeleteFunc(terms, func(term string) bool { return term == "result" })
		for _, hit := range hits {
			if !slices.Contains(hit.projects, scope.Projects[0].ID) {
				continue
			}
			sameDate := false
			if hit.Kind == "ai_conversation" && hit.At != nil {
				at := hit.At.In(loc)
				sameDate = strings.EqualFold(date, at.Format("January 2")) || strings.EqualFold(date, at.Format("Jan 2")) || date == at.Format(time.DateOnly)
			}
			if hit.Kind == "ai_summary" {
				for _, line := range importEvidenceLines(hit.rawBody) {
					if strings.HasPrefix(strings.ToLower(line), "historical ") && strings.EqualFold(date, dateValue.FindString(line)) {
						sameDate = true
						break
					}
				}
			}
			if !sameDate {
				continue
			}
			span := assessSourceSpan(topic, terms, hit, true, true)
			if !usableSpan(span, true, true) {
				continue
			}
			index := slices.IndexFunc(result.Citations, func(c searchResult) bool { return c.ID == hit.ID })
			if index == -1 {
				index = len(result.Citations)
				result.Citations = append(result.Citations, hit)
			}
			result.Citations[index].Evidence = append(result.Citations[index].Evidence, span)
			evidence = append(evidence, fmt.Sprintf("%s [%d]", span.Text, index+1))
			break
		}
	}
	if len(evidence) == 0 {
		return searchEvidence{Status: "unsupported", Answer: "I couldn’t find a linked discussion from that date that addresses the requested topics.", Citations: []searchResult{}}
	}
	result.Answer = "The linked discussion mentions:\n\n" + strings.Join(evidence, "\n")
	return result
}

func assessSearchEvidence(question string, scope searchContext, hits []searchResult) searchEvidence {
	result := searchEvidence{Status: "no_sources", Answer: "I couldn’t find matching evidence in your connected sources.", Citations: []searchResult{}}
	if scope.Ambiguous {
		result.Status, result.Answer = "ambiguous", "Which project did you mean? The retrieved sources are available below."
		if scope.Method == "explicit" {
			result.Answer = "The project named in the question differs from the selected project. Which project did you mean?"
		} else if scope.Method == "recent_context" {
			result.Answer = fmt.Sprintf("Did you mean %s, the project from your previous search?", scope.Projects[0].Name)
		}
		return result
	}
	if len(hits) == 0 {
		return result
	}
	if lookupIntent.MatchString(question) {
		result.Status, result.Answer = "sources", "See the retrieved sources below."
		return result
	}
	result.Status = "unsupported"
	result.Answer = "I found related sources, but couldn’t find evidence that answers this question."
	parts := strings.SplitN(questionParts.ReplaceAllString(question, "? ${1}"), "? ", 5)
	covered := make([]map[string]bool, len(parts))
	partScopes := make([][]string, len(parts))
	var aliases []entityAlias
	for _, project := range scope.Projects {
		aliases = append(aliases, entityAlias{project, project.Match, scope.Method}, entityAlias{project, project.Name, scope.Method})
	}
	allProjects := scope.ids()
	for i, part := range parts {
		covered[i] = map[string]bool{}
		partScopes[i] = matchSearchEntities(part, aliases).ids()
		if len(partScopes[i]) == 0 {
			partScopes[i] = allProjects
		}
		if len(partScopes[i]) == 0 {
			partScopes[i] = []string{""}
		}
	}
	historical := historyIntent.MatchString(question) || sourceComparison.MatchString(strings.ToLower(question))
	asksAboutProposal := quoteIntent.MatchString(question)
	hasConflict, hasContext, hasOpenQuestion := false, false, false
	dates := map[string]bool{}
	ranked := []searchResult{}
	ids := allProjects
	providers := comparisonProviders(question)
	for _, hit := range hits {
		if len(providers) >= 2 && !slices.Contains(providers, hit.Provider) {
			continue
		}
		if len(ids) > 0 && !slices.ContainsFunc(ids, func(id string) bool { return slices.Contains(hit.projects, id) }) {
			continue
		}
		citation := hit
		citation.Evidence = nil
		for i, part := range parts {
			if !slices.ContainsFunc(partScopes[i], func(id string) bool { return id == "" || slices.Contains(hit.projects, id) }) {
				continue
			}
			terms := evidenceTerms(part, scope.terms)
			if strings.Contains(strings.ToLower(part), "prefer") {
				terms = slices.DeleteFunc(terms, func(term string) bool { return term == "format" })
			}
			span := assessSourceSpan(part, terms, hit, historical, asksAboutProposal)
			span.part = i
			if span.Text != "" {
				citation.Evidence = append(citation.Evidence, span)
			}
		}
		if len(citation.Evidence) > 0 {
			ranked = append(ranked, citation)
		}
	}
	// Reserve room for distinct subquestions and named projects before corroborating excerpts.
	var picked []searchResult
	for _, c := range ranked {
		addsCoverage := false
		for _, span := range c.Evidence {
			if !usableSpan(span, historical, asksAboutProposal) {
				continue
			}
			for _, id := range partScopes[span.part] {
				if (id == "" || slices.Contains(c.projects, id)) && !covered[span.part][id] {
					covered[span.part][id] = true
					addsCoverage = true
				}
			}
		}
		if addsCoverage {
			picked = append(picked, c)
		}
		if len(picked) == 8 {
			break
		}
	}
	for _, c := range ranked {
		if len(picked) == 8 {
			break
		}
		if !slices.ContainsFunc(picked, func(earlier searchResult) bool { return earlier.ID == c.ID }) {
			picked = append(picked, c)
		}
	}
	var excerpts []string
	for i, c := range picked {
		for _, span := range c.Evidence {
			hasContext = hasContext || span.Category == "proposal" || span.Category == "historical" || span.Category == "rejected"
			hasOpenQuestion = hasOpenQuestion || span.Category == "open_question"
			hasConflict = hasConflict || span.Category == "conflicting"
			if usableSpan(span, historical, asksAboutProposal) {
				if date := dateValue.FindString(span.Text); date != "" {
					dates[strings.ToLower(date)] = true
				}
			}
			var labels []string
			if len(allProjects) > 1 {
				for _, project := range scope.Projects {
					if slices.Contains(c.projects, project.ID) {
						labels = append(labels, project.Name)
					}
				}
			}
			if label := evidenceLabels[span.Category]; label != "" {
				labels = append(labels, label)
			}
			prefix := ""
			if len(labels) > 0 {
				prefix = strings.Join(labels, " · ") + " — "
			}
			excerpts = append(excerpts, fmt.Sprintf("%s%s [%d]", prefix, span.Text, i+1))
		}
	}
	result.Citations = picked
	if result.Citations == nil {
		result.Citations = []searchResult{}
	}
	supported, complete := false, true
	if len(providers) >= 2 {
		for _, provider := range providers {
			complete = complete && slices.ContainsFunc(picked, func(c searchResult) bool {
				return c.Provider == provider && slices.ContainsFunc(c.Evidence, func(span evidenceSpan) bool {
					return usableSpan(span, historical, asksAboutProposal)
				})
			})
		}
	}
	for i, projects := range partScopes {
		for _, id := range projects {
			supported = supported || covered[i][id]
			complete = complete && covered[i][id]
		}
	}
	switch {
	case hasConflict || len(dates) > 1 && len(parts) == 1 && len(allProjects) <= 1 && (comparisonConflict.MatchString(question) || dateIntent.MatchString(question)):
		result.Status, result.Answer = "conflicting", "The sources report different accounts or dates."
	case supported:
		if !complete {
			result.Status, result.Answer = "partial", "The sources support part of the question. I couldn’t verify the rest."
		} else {
			result.Status, result.Answer = "supported", "Relevant evidence from your sources"
		}
	case hasContext:
		result.Answer = "I found a proposal, rejection, or historical reference, but no confirmation of the requested claim."
	case hasOpenQuestion:
		result.Answer = "A source records this as an open question."
	}
	if len(excerpts) > 0 {
		result.Answer += "\n\n" + strings.Join(excerpts, "\n")
	}
	return result
}

var evidenceLabels = map[string]string{
	"conflicting":  "Conflicting evidence",
	"historical":   "Historical evidence",
	"open_issue":   "Open GitHub issue",
	"proposal":     "Proposal or assistant statement",
	"quoted":       "Quotation",
	"hypothetical": "Hypothetical",
}

func usableSpan(span evidenceSpan, history, proposal bool) bool {
	switch span.Category {
	case "direct", "rejected", "conflicting", "open_issue":
		return true
	case "historical":
		return history
	case "proposal", "quoted", "hypothetical":
		return proposal
	default:
		return false
	}
}

func assessSourceSpan(question string, terms []string, hit searchResult, history, asksAboutProposal bool) evidenceSpan {
	if openIssueQuestion(question) {
		terms = slices.DeleteFunc(terms, func(term string) bool {
			return slices.Contains([]string{"issue", "open", "github", "unfinished", "outstand", "need"}, term)
		})
		if hit.Provider == "github" && hit.Kind == "issue" && hit.state == "open" && includesTerms(hit.Title+" "+hit.rawBody, terms) && hit.Title != "" {
			return evidenceSpan{Text: hit.Title, Category: "open_issue"}
		}
		return evidenceSpan{}
	}
	if len(terms) == 0 {
		return evidenceSpan{}
	}
	body := hit.rawBody
	if hit.Kind == "mail" {
		if loc := quotedMail.FindStringIndex(body); loc != nil {
			body = body[:loc[0]]
		}
	}
	ordinary := importEvidenceLines(exampleBlock.ReplaceAllString(body, ""))
	if hit.correction != "" {
		ordinary = importEvidenceLines(hit.correction)
		hit.role = "user"
	}
	// Keep indexed decision spans eligible even when they occur beyond the raw excerpt boundary.
	var stored []string
	for line := range hit.decisions {
		stored = append(stored, line)
	}
	slices.Sort(stored)
	if hit.correction == "" {
		ordinary = append(stored, ordinary...)
	}
	first := true
	best := evidenceSpan{}
	for _, line := range ordinary {
		state := hit.decisions[line]
		if importProject.MatchString(line) || strings.HasPrefix(line, "Alias:") || strings.HasPrefix(line, "Formerly:") {
			continue
		}
		for _, sentence := range sentenceParts.FindAllString(line, -1) {
			sentence = strings.TrimSpace(sentence)
			relevant := includesTerms(sentence, terms)
			if !relevant && first && (hit.correction == "" || hit.Kind == "user_note") && !quoteMarker.MatchString(hit.Title) {
				relevant = includesTerms(hit.Title+" "+sentence, terms) && slices.ContainsFunc(terms, func(term string) bool {
					return includesTerms(sentence, []string{term})
				})
			}
			first = false
			if !relevant || len(sentence) < 12 || len([]rune(sentence)) > 500 {
				continue
			}
			category := "direct"
			switch {
			case state == "needs_review":
				category = "conflicting"
			case state == "superseded" || historicalMarker.MatchString(sentence):
				category = "historical"
			case state == "owner_confirmed":
				category = "direct"
			case hit.role == "assistant":
				category = "proposal"
			case rejection.MatchString(sentence):
				category = "rejected"
			case strings.HasSuffix(sentence, "?") || strings.HasPrefix(strings.ToLower(sentence), "open question:") || noValue.MatchString(sentence):
				category = "open_question"
			case quoteMarker.MatchString(sentence):
				category = "hypothetical"
			case state == "proposal" || state != "current" && proposalMarker.MatchString(sentence) && !committedDecision.MatchString(sentence) && hit.Kind != "decision":
				category = "proposal"
			case hit.Kind != "decision" && actorIntent.MatchString(question) && decisionIntent.MatchString(question) &&
				((hit.Kind == "mail" && hit.role != "user") || state == "" && !committedDecision.MatchString(sentence)):
				category = "partial"
			case (dateIntent.MatchString(question) || dateQuestion.MatchString(question)) && !dateValue.MatchString(sentence):
				category = "partial"
			case secretValueIntent.MatchString(question) && !numberValue.MatchString(sentence):
				category = "partial"
			case openWorkIntent.MatchString(question) && (hit.state == "closed" || completedWork.MatchString(sentence)):
				category = "historical"
			case openWorkIntent.MatchString(question) && hit.state != "open" && !plannedLine.MatchString(sentence) && !promise.MatchString(sentence):
				category = "partial"
			}
			span := evidenceSpan{Text: sentence, Category: category, state: state}
			if usableSpan(span, history, asksAboutProposal) {
				return span
			}
			if best.Text == "" || category != "partial" && best.Category == "partial" {
				best = span
			}
		}
	}
	if asksAboutProposal && hit.correction == "" {
		for _, block := range exampleBlock.FindAllString(body, -1) {
			if _, content, ok := strings.Cut(block, "\n"); ok && len([]rune(content)) <= 500 && includesTerms(content, terms) {
				return evidenceSpan{Text: content, Category: "hypothetical"}
			}
		}
		for _, line := range strings.Split(body, "\n") {
			if quote := strings.TrimSpace(line); strings.HasPrefix(quote, ">") && len([]rune(quote)) <= 500 && includesTerms(quote, terms) {
				return evidenceSpan{Text: quote, Category: "quoted"}
			}
		}
	}
	// Similarity alone can find a source, but a merely partial lexical match is left in raw results.
	if best.Category == "partial" || best.Category == "hypothetical" && !asksAboutProposal {
		return evidenceSpan{}
	}
	return best
}
