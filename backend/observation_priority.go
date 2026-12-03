package main

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

type observationPriorityCandidate struct {
	id, title, reason, taskStatus string
	provider, subject             string
	shownAt                       time.Time
	confidence, taskPriority      int
	due, taskDue                  *time.Time
	unfinishedDependency          bool
}

type observationPriority struct {
	candidate    observationPriorityCandidate
	baselineRank int
	points       int
	explanations []string
}

// Rank observations already admitted by the trial. A blocker is a reason to
// investigate, and its ranking does not make the task ready to execute.
func rankObservationPriorities(candidates []observationPriorityCandidate, now time.Time) []observationPriority {
	ranked := make([]observationPriority, 0, len(candidates))
	for i, candidate := range candidates {
		item := observationPriority{candidate: candidate, baselineRank: i + 1}
		add := func(points int, explanation string) {
			item.points += points
			item.explanations = append(item.explanations, explanation)
		}
		due, dueSource := candidate.due, "Observation time"
		if candidate.taskDue != nil && (due == nil || !candidate.taskDue.After(*due)) {
			due, dueSource = candidate.taskDue, "Confirmed commitment deadline"
		}
		if due != nil {
			switch remaining := due.Sub(now); {
			case remaining <= 0:
				add(50, dueSource+" has passed")
			case remaining <= 24*time.Hour:
				add(45, dueSource+" is within 24 hours")
			case remaining <= 7*24*time.Hour:
				add(25, dueSource+" is within 7 days")
			}
		}
		if candidate.taskStatus != "" {
			add(15, "Linked to a confirmed commitment")
			switch candidate.taskPriority {
			case 1:
				add(25, "Commitment is marked high priority")
			case 2:
				add(10, "Commitment is marked normal priority")
			}
			switch candidate.taskStatus {
			case "in_progress":
				add(5, "Commitment is already in progress")
			case "waiting":
				add(-10, "Commitment is marked waiting")
			}
		} else if candidate.reason == "mail_commitment" {
			add(8, "A sent message records a commitment")
		}
		switch {
		case candidate.unfinishedDependency:
			add(18, "A dependency remains unfinished")
		case candidate.taskStatus == "blocked":
			add(18, "Confirmed commitment is marked blocked")
		case candidate.reason == "file_blocker" || candidate.reason == "github_blocker":
			add(18, "Source explicitly reports a blocker")
		case candidate.reason == "calendar_conflict":
			add(10, "Two scheduled events overlap")
		}
		add(candidate.confidence/10, fmt.Sprintf("Observation confidence %d/100", candidate.confidence))
		ranked = append(ranked, item)
	}
	slices.SortStableFunc(ranked, func(a, b observationPriority) int { return cmp.Compare(b.points, a.points) })
	return ranked
}

// Compare the published trial candidates in briefing API order. The shadow
// cannot publish additional candidates or modify their feedback or positions.
func observationPrioritySnapshot(ctx context.Context, conn interface {
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}, owner string) (observationPriorityComparison, error) {
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return observationPriorityComparison{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	rows, err := tx.Query(ctx, `WITH listed AS (
 SELECT DISTINCT ON (coalesce(p.task,p.id)) p.id,coalesce(p.title,'') AS title,p.reason,p.due_at,p.confidence,p.provider,p.shown_at,coalesce(p.task,p.source)::text AS subject,
        coalesce(t.status,'') AS status,coalesce(t.priority,0) AS priority,t.due_at AS task_due,
        EXISTS(SELECT 1 FROM task_dependencies d JOIN tasks dep ON (dep.owner,dep.id)=(d.owner,d.dependency)
        WHERE (d.owner,d.task)=(t.owner,t.id) AND dep.status<>'completed') AS unfinished_dependency
 FROM proactive_current p LEFT JOIN proactive_confirmed_tasks t ON (t.owner,t.id)=(p.owner,p.task)
 WHERE p.owner=$1 AND p.observation_trial AND p.shown_at IS NOT NULL
 AND NOT EXISTS(SELECT 1 FROM proactive_suggestions prior WHERE prior.owner=p.owner AND prior.task=p.task
 AND prior.observation_trial AND (prior.dismissed_at IS NOT NULL OR prior.snoozed_until>now()))
 ORDER BY coalesce(p.task,p.id),(p.reason='task_blocked') DESC,p.due_at NULLS LAST,p.confidence DESC,p.observed_at DESC,p.id
 ) SELECT now(),id,title,reason,due_at,confidence,status,priority,task_due,unfinished_dependency,provider,coalesce(subject,''),shown_at
 FROM listed ORDER BY due_at NULLS LAST,confidence DESC,id LIMIT 20`, owner)
	if err != nil {
		return observationPriorityComparison{}, err
	}
	var now time.Time
	candidates, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (observationPriorityCandidate, error) {
		var c observationPriorityCandidate
		err := row.Scan(&now, &c.id, &c.title, &c.reason, &c.due, &c.confidence, &c.taskStatus, &c.taskPriority, &c.taskDue, &c.unfinishedDependency, &c.provider, &c.subject, &c.shownAt)
		return c, err
	})
	if err != nil {
		return observationPriorityComparison{}, err
	}
	comparison := observationPriorityComparison{contextual: rankObservationPriorities(candidates, now)}
	if len(candidates) == 0 {
		return comparison, nil
	}
	rows, err = tx.Query(ctx, `SELECT provider,reason,coalesce(task,source)::text,trial_feedback,shown_at FROM proactive_suggestions
 WHERE owner=$1 AND observation_trial AND shown_at>=now()-interval '60 days'
 AND (task IS NOT NULL OR source IS NOT NULL) AND trial_feedback IN('useful','irrelevant')
 ORDER BY shown_at DESC,id LIMIT 500`, owner)
	if err != nil {
		return observationPriorityComparison{}, err
	}
	ratings, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (observationRating, error) {
		var rating observationRating
		err := row.Scan(&rating.provider, &rating.reason, &rating.subject, &rating.decision, &rating.shownAt)
		return rating, err
	})
	if err != nil {
		return observationPriorityComparison{}, err
	}
	comparison.personalized = personalizeObservationPriorities(comparison.contextual, ratings)
	return comparison, nil
}

type observationRating struct {
	provider, reason, subject, decision string
	shownAt                             time.Time
}

type observationPriorityComparison struct {
	contextual, personalized []observationPriority
}

func (a *app) observationPriorityPreview(w http.ResponseWriter, r *http.Request) {
	comparison, err := observationPrioritySnapshot(r.Context(), a.db, uid(r))
	if err != nil {
		internal(w, err)
		return
	}
	type row struct {
		ID           string   `json:"id"`
		Title        string   `json:"title"`
		Baseline     int      `json:"baseline"`
		Contextual   int      `json:"contextual"`
		Personalized int      `json:"personalized"`
		Explanations []string `json:"explanations"`
	}
	positions := make(map[string]int, len(comparison.contextual))
	for i, item := range comparison.contextual {
		positions[item.candidate.id] = i + 1
	}
	result := make([]row, 0, len(comparison.personalized))
	for i, item := range comparison.personalized {
		c := item.candidate
		result = append(result, row{c.id, c.title, item.baselineRank, positions[c.id], i + 1, item.explanations})
	}
	encode(w, 200, result)
}

// Ratings are ordered newest first. Count each linked task or source once in
// its provider and reason group, and exclude the candidate's own evidence.
// shortcut: the earlier shown time is a proxy for prior evidence, use a rating timestamp before historical replay.
func personalizeObservationPriorities(contextual []observationPriority, ratings []observationRating) []observationPriority {
	personalized := slices.Clone(contextual)
	for i, item := range personalized {
		c := item.candidate
		seen := map[string]bool{c.subject: true}
		useful, irrelevant := 0, 0
		for _, rating := range ratings {
			if rating.provider != c.provider || rating.reason != c.reason || !rating.shownAt.Before(c.shownAt) || seen[rating.subject] {
				continue
			}
			seen[rating.subject] = true
			if rating.decision == "useful" {
				useful++
			} else {
				irrelevant++
			}
		}
		if total := useful + irrelevant; total >= 3 {
			if adjustment := 5 * (useful - irrelevant) / total; adjustment != 0 {
				personalized[i].points += adjustment
				personalized[i].explanations = append(slices.Clone(item.explanations),
					fmt.Sprintf("Prior %s ratings for this reason: %d useful, %d irrelevant (%+d)", c.provider, useful, irrelevant, adjustment))
			}
		}
	}
	slices.SortStableFunc(personalized, func(a, b observationPriority) int { return cmp.Compare(b.points, a.points) })
	return personalized
}
