package main

import (
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"
)

type competingDecision struct {
	ID        string `json:"id"`
	Statement string `json:"statement"`
	Source    string `json:"source"`
	Title     string `json:"title"`
}

// Only active owner-visible decisions in the same fact group can be resolved together.
const competingDecisions = `SELECT other.id,other.statement,s.id,s.title FROM memories chosen
 JOIN memories other ON (other.owner,other.fact_project,other.fact_topic)=(chosen.owner,chosen.fact_project,chosen.fact_topic)
 JOIN sources s ON (s.owner,s.id)=(other.owner,other.source)
 JOIN memory_decisions selected ON (selected.owner,selected.id)=(chosen.owner,chosen.id)
 JOIN memory_decisions candidate ON (candidate.owner,candidate.id)=(other.owner,other.id)
 WHERE chosen.owner=$1 AND chosen.id=$2 AND chosen.fact_project<>'' AND chosen.fact_topic<>'' AND chosen.fact_key<>''
 AND chosen.fact_type='decision' AND chosen.decision_state IN('approved','replacement') AND chosen.invalidated_at IS NULL
 AND selected.resolution<>'superseded'
 AND other.fact_type='decision' AND other.decision_state IN('approved','replacement') AND other.invalidated_at IS NULL AND NOT s.suppressed
 AND (candidate.resolution<>'superseded' OR other.owner_superseded_by=candidate.replacement)
 AND (other.id=chosen.id OR other.fact_key<>chosen.fact_key)
 ORDER BY other.id LIMIT 51`

func (a *app) decisionResolution(w http.ResponseWriter, r *http.Request) {
	ctx, owner, chosen := r.Context(), uid(r), sqlID(r)
	if !uuidRE.MatchString(chosen) {
		fail(w, 404, "Decision not found")
		return
	}
	var input struct{ Supersede []string }
	if r.Method == http.MethodPost {
		if !decode(w, r, &input) {
			return
		}
		if len(input.Supersede) > 49 {
			fail(w, 400, "Review at most 49 competing decisions")
			return
		}
		for _, id := range input.Supersede {
			if !uuidRE.MatchString(id) {
				fail(w, 400, "Invalid competing decision")
				return
			}
		}
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if r.Method != http.MethodGet {
		if err := lockOwner(ctx, tx, owner); err != nil {
			internal(w, err)
			return
		}
	}
	if r.Method == http.MethodDelete {
		tag, err := tx.Exec(ctx, `UPDATE memories displaced SET owner_superseded_by=NULL
 WHERE displaced.owner=$1 AND displaced.owner_superseded_by=$2
 AND EXISTS (SELECT 1 FROM memory_decisions d WHERE (d.owner,d.id)=($1,$2) AND d.owner_confirmed)`, owner, chosen)
		if err != nil {
			internal(w, err)
			return
		}
		if tag.RowsAffected() == 0 {
			fail(w, 409, "There is no current resolution to restore")
			return
		}
		finishDecisionReview(w, r, tx, owner, chosen)
		return
	}
	query := competingDecisions
	if r.Method != http.MethodGet {
		query += " FOR UPDATE OF chosen,other"
	}
	rows, err := tx.Query(ctx, query, owner, chosen)
	if err != nil {
		internal(w, err)
		return
	}
	members, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (competingDecision, error) {
		var item competingDecision
		err := row.Scan(&item.ID, &item.Statement, &item.Source, &item.Title)
		return item, err
	})
	if err != nil {
		internal(w, err)
		return
	}
	if !slices.ContainsFunc(members, func(item competingDecision) bool { return item.ID == chosen }) {
		fail(w, 404, "Decision not found")
		return
	}
	if r.Method == http.MethodGet {
		if len(members) > 50 {
			fail(w, 409, "This conflict has too many decisions to review together")
			return
		}
		encode(w, 200, members)
		return
	}

	var displaced []string
	for _, item := range members {
		if item.ID != chosen {
			displaced = append(displaced, item.ID)
		}
	}
	slices.Sort(input.Supersede)
	if len(displaced) == 0 || len(members) > 50 || !slices.Equal(displaced, input.Supersede) {
		fail(w, 409, "The competing decisions changed. Review them again.")
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE memories SET owner_superseded_by=$2
 WHERE owner=$1 AND id=ANY($3::uuid[])`, owner, chosen, displaced); err != nil {
		internal(w, err)
		return
	}
	finishDecisionReview(w, r, tx, owner, chosen)
}

func finishDecisionReview(w http.ResponseWriter, r *http.Request, tx pgx.Tx, owner, chosen string) {
	ctx := r.Context()
	_, err := tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, "Decision review updated for "+chosen)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, true)
}
