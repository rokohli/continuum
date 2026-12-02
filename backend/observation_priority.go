package main

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

type observationPriorityCandidate struct {
	id, reason, taskStatus   string
	provider, subject        string
	shownAt                  time.Time
	confidence, taskPriority int
	due, taskDue             *time.Time
	unfinishedDependency     bool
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
