package home

import (
	"context"
	"errors"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"continuum/internal/core"
	"continuum/internal/memory"

	"github.com/jackc/pgx/v5"
)

var homeForgetNumberRE = regexp.MustCompile(`(?i)^(?:(?:the|option|number)\s+)?([1-5]|first|second|third|fourth|fifth)(?:st|nd|rd|th)?(?:\s+one)?[.!]*$`)

// HomeSearchFallback returns a partial answer from observed search results when the inference loop hits its step limit.
func HomeSearchFallback(observations []Observation, lastContext *memory.SearchContext, message string) (Reply, bool) {
	for i := len(observations) - 1; i >= 0; i-- {
		if observations[i].Capability != "search" {
			continue
		}
		prevSearch, ok := observations[i].Result.(SearchObservation)
		if !ok || strings.TrimSpace(prevSearch.Answer) == "" {
			continue
		}
		if prevSearch.Status == "ambiguous" {
			reply := prevSearch.AssistantReply
			reply.Context = lastContext
			return Reply{AssistantReply: reply, Question: true}, true
		}
		if !HomeWriteIntent(message) && len(prevSearch.Citations) > 0 &&
			(prevSearch.Status == "supported" || prevSearch.Status == "partial" || prevSearch.Status == "attributed" || prevSearch.Status == "sources") {
			reply := prevSearch.AssistantReply
			reply.Context = lastContext
			reply.Status = "partial"
			reply.Warning = "Home could not finish the request. These are the Memory results it found."
			snippet := strings.TrimSpace(prevSearch.Citations[0].Body)
			if snippet != "" && !strings.Contains(strings.ToLower(reply.Answer), strings.ToLower(core.Truncate(snippet, 60))) {
				reply.Answer = strings.TrimSpace(reply.Answer) + "\n\n" + core.Truncate(snippet, 500)
			}
			SanitizeAssistantReplyURLs(&reply)
			return Reply{AssistantReply: reply}, true
		}
	}
	return Reply{}, false
}

// CloudModelConfigured reports whether hosted cloud inference environment credentials and pricing are configured.
func CloudModelConfigured() bool {
	cents, err := strconv.Atoi(os.Getenv("CLOUD_MODEL_CENTS_PER_CALL"))
	return err == nil && cents >= 1 && os.Getenv("CLOUD_MODEL_KEY") != "" &&
		os.Getenv("CLOUD_MODEL_URL") != "" && os.Getenv("CLOUD_MODEL_NAME") != ""
}

// HomeUnavailableFallback handles read-only Home queries deterministically when local Ollama is unavailable.
func (s *Service) HomeUnavailableFallback(ctx context.Context, owner string, cfg core.Settings, thread Thread, in Input, started time.Time) Reply {
	if !HomeWriteIntent(in.Message) {
		if reply, handled, err := s.AssistantContext(ctx, owner, in.Message, cfg.Timezone, started); err == nil && handled {
			if reply.Warning == "" {
				reply.Warning = "Local Ollama is unavailable. Answered using deterministic workspace lookup."
			}
			return Reply{AssistantReply: reply}
		}
		if question := strings.TrimSpace(in.Message); question != "" && len(question) <= 1000 {
			res, _, svcErr := s.deps.Memory.SearchMemory(ctx, owner, memory.RetrievalMode{NoSynthesis: true}, memory.SearchInput{
				Question: question, Entity: thread.Project,
			})
			if svcErr == nil && (res.Status == "supported" || res.Status == "partial" || res.Status == "conflicting" || res.Status == "attributed" || len(res.Citations) > 0 || len(res.Results) > 0) {
				reply := AssistantReply{
					Answer:    res.Answer,
					Status:    res.Status,
					Citations: res.Citations,
					Context:   &res.Context,
					Warning:   res.Warning,
				}
				if len(reply.Citations) == 0 && len(res.Results) > 0 {
					reply.Citations = res.Results[:min(3, len(res.Results))]
				}
				if reply.Answer == "" && len(reply.Citations) > 0 {
					reply.Answer = "Local Ollama is unavailable, so synthesis is offline. Top matching sources: " + reply.Citations[0].Title
				}
				reply.Warning = "Local Ollama is unavailable. Showing local Memory search results without AI synthesis."
				SanitizeAssistantReplyURLs(&reply)
				return Reply{AssistantReply: reply, View: "settings"}
			}
		}
	}
	installed, listErr := s.deps.LocalInstalledChatModels(ctx)
	answer := "Local Ollama is unavailable. Start Ollama with an installed chat model, then retry."
	if cfg.Model != "" && listErr == nil && len(installed) > 0 {
		answer = "Configured local Ollama model " + cfg.Model + " is unavailable. Installed chat models: " + strings.Join(installed, ", ") + ". Choose an installed model in Settings or pull " + cfg.Model + ", then retry."
	} else if CloudModelConfigured() {
		answer += " You can also enable cloud reasoning in Settings and approve a single-turn hosted request."
	}
	return Reply{AssistantReply: AssistantReply{Answer: answer}, View: "settings"}
}

// HomeChecklistReply handles a user's reply selecting one checklist file for a pending project review.
func (s *Service) HomeChecklistReply(ctx context.Context, owner, thread string, replyTo int64, message string, scope *memory.SearchContext, started time.Time) (*Reply, error) {
	var selection *ChecklistFollowup
	err := s.deps.DB.QueryRow(ctx, `SELECT (SELECT reply->'checklist_followup' FROM home_turns
 WHERE owner=$1 AND id=$2 AND thread_id=$3)`, owner, replyTo, thread).Scan(&selection)
	if err != nil || selection == nil {
		return nil, err
	}
	chosenPath, ok := s.deps.ChooseChecklistPath(selection.Paths, message)
	if !ok {
		return nil, nil
	}
	selection.Request.Checklist = chosenPath
	if selection.Request.Goal != selection.UserGoal || selection.Request.CalendarTiming != "" {
		tx, err := s.deps.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			return nil, err
		}
		current, err := CurrentHomeReplay(ctx, tx, owner, selection.Replay)
		_ = tx.Rollback(ctx)
		if err != nil {
			return nil, err
		}
		if !current {
			return &Reply{AssistantReply: AssistantReply{Answer: "The context for that checklist choice changed. Please restate what you want updated and when to schedule it."}, Question: true}, nil
		}
	}
	_, reply, problem := s.PrepareHomeProjectReview(ctx, owner, selection.Request, scope, toChecklistPrepOrigin(started, selection.Replay), selection.UserGoal)
	if reply == nil {
		reply = &Reply{AssistantReply: AssistantReply{Answer: problem}}
	}
	return reply, nil
}

// HomeForgetReply handles a user's confirmation or choice reply for a pending forget prompt.
func (s *Service) HomeForgetReply(ctx context.Context, owner, thread string, replyTo int64, message string) (*Reply, error) {
	var target *Forget
	var choices []string
	err := s.deps.DB.QueryRow(ctx, `SELECT reply->'forget',reply->'forget_choices' FROM home_turns
 WHERE owner=$1 AND id=$2 AND thread_id=$3`, owner, replyTo, thread).Scan(&target, &choices)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	msg := strings.TrimSpace(message)
	if target == nil {
		if len(choices) == 0 {
			return nil, nil
		}
		if homeConfirmNoRE.MatchString(msg) {
			return &Reply{AssistantReply: AssistantReply{Answer: "Kept those memories."}}, nil
		}
		return s.HomeForgetSelection(ctx, owner, choices, msg)
	}
	if !core.UUIDRE.MatchString(target.ID) {
		return nil, nil
	}
	switch {
	case homeConfirmYesRE.MatchString(msg):
		tx, err := s.deps.DB.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback(ctx)
		if err = core.LockOwner(ctx, tx, owner); err != nil {
			return nil, err
		}
		count, err := memory.ForgetMemoryTx(ctx, tx, owner, target.ID)
		if err != nil {
			return nil, err
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, err
		}
		if count == 0 {
			return &Reply{AssistantReply: AssistantReply{Answer: "That memory was already removed."}}, nil
		}
		return &Reply{AssistantReply: AssistantReply{Answer: "Forgot: “" + target.Statement + "”."}}, nil
	case homeConfirmNoRE.MatchString(msg):
		return &Reply{AssistantReply: AssistantReply{Answer: "Kept that memory."}}, nil
	default:
		return nil, nil
	}
}

// HomeForgetSelection narrows multiple candidate forget items based on a numeric or exact-text reply.
func (s *Service) HomeForgetSelection(ctx context.Context, owner string, choices []string, message string) (*Reply, error) {
	numbered := homeForgetNumberRE.FindStringSubmatch(message)
	if numbered != nil {
		option := strings.ToLower(numbered[1])
		index := slices.Index([]string{"first", "second", "third", "fourth", "fifth"}, option)
		if len(option) == 1 {
			index = int(option[0] - '1')
		}
		if index < 0 || index >= len(choices) {
			return nil, nil
		}
		choices = choices[index : index+1]
	}

	rows, err := s.deps.DB.Query(ctx, `SELECT m.id::text,coalesce(m.source::text,''),m.statement,coalesce(s.title,'')
 FROM memories m LEFT JOIN sources s ON (s.owner,s.id)=(m.owner,m.source)
 WHERE m.owner=$1 AND m.id=ANY(($2::text[])::uuid[]) AND m.invalidated_at IS NULL
 AND (s.id IS NULL OR NOT s.suppressed)`, owner, choices)
	if err != nil {
		return nil, err
	}
	matches, err := pgx.CollectRows(rows, scanHomeForget)
	if err != nil {
		return nil, err
	}
	if numbered == nil {
		message = strings.TrimSpace(strings.Trim(message, "\"“”"))
		matches = slices.DeleteFunc(matches, func(item Forget) bool {
			return !strings.EqualFold(message, strings.TrimSpace(item.Statement)) &&
				!strings.EqualFold(message, core.Truncate(item.Statement, 120))
		})
	}
	if len(matches) != 1 {
		return nil, nil
	}
	return HomeForgetConfirmation(matches[0], nil), nil
}

// HomeForgetConfirmation formats the confirmation prompt for forgetting one exact memory.
func HomeForgetConfirmation(item Forget, scope *memory.SearchContext) *Reply {
	origin := ""
	if item.SourceTitle != "" && item.SourceTitle != "Saved preference" {
		origin = " from " + item.SourceTitle
	}
	return &Reply{
		AssistantReply: AssistantReply{Answer: "Forget this saved memory" + origin + ": “" + item.Statement + "”?", Context: scope},
		Question:       true,
		Forget:         &item,
	}
}

func scanHomeForget(row pgx.CollectableRow) (Forget, error) {
	var item Forget
	err := row.Scan(&item.ID, &item.Source, &item.Statement, &item.SourceTitle)
	return item, err
}

// FindForgetCandidates searches active memories matching query and optional projectID.
func (s *Service) FindForgetCandidates(ctx context.Context, owner, query, projectID string) ([]Forget, error) {
	runQuery := func(tsQuery string) ([]Forget, error) {
		rows, err := s.deps.DB.Query(ctx, `SELECT m.id::text,coalesce(m.source::text,''),m.statement,coalesce(s.title,'')
 FROM memories m LEFT JOIN sources s ON (s.owner,s.id)=(m.owner,m.source)
 WHERE m.owner=$1 AND m.invalidated_at IS NULL
 AND (s.id IS NULL OR NOT s.suppressed)
 AND ($3='' OR (s.id IS NOT NULL AND EXISTS(
   SELECT 1 FROM source_entities x WHERE (x.owner,x.source,x.entity)=(m.owner,s.id,$3::uuid) AND `+core.ActiveRelationship+`
 )))
 AND (($4<>'' AND to_tsvector('english',m.statement||' '||coalesce(s.title,'')) @@ to_tsquery('english',$4))
   OR ($4='' AND to_tsvector('english',m.statement||' '||coalesce(s.title,'')) @@ websearch_to_tsquery('english',$2))
   OR strpos(lower(m.statement||' '||coalesce(s.title,'')),lower($2))>0)
 ORDER BY (lower(btrim(m.statement))=lower(btrim($2))) DESC,
          (m.provenance='user') DESC,
          (coalesce(s.kind,'')='user_note') DESC,
          m.created_at DESC,m.id
 LIMIT 5`, owner, query, projectID, tsQuery)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, scanHomeForget)
	}
	items, err := runQuery("")
	if err != nil || len(items) > 0 {
		return items, err
	}
	const stop = " a an the i my me we our you your about for of with in by as to on from and or that this preference preferences note notes memory memories saved remembered "
	var useful []string
	for _, term := range memory.WordsRE.FindAllString(strings.ToLower(query), -1) {
		if !strings.Contains(stop, " "+term+" ") && !slices.Contains(useful, term) {
			useful = append(useful, term)
		}
	}
	if len(useful) == 0 {
		return nil, nil
	}
	items, err = runQuery(strings.Join(useful, " & "))
	if err != nil || len(items) > 0 || len(useful) == 1 {
		return items, err
	}
	return runQuery(strings.Join(useful, " | "))
}
