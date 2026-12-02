package main

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestObservationReadOnlyShadow(t *testing.T) {
	dsn := os.Getenv("CONTINUUM_OBSERVATION_SHADOW_DSN")
	if dsn == "" {
		t.Skip("CONTINUUM_OBSERVATION_SHADOW_DSN is unset")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal("could not connect to the authorized local database")
	}
	defer conn.Close(context.Background())
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal("could not start read-only evaluation")
	}
	defer tx.Rollback(context.Background())
	var owner, zone string
	err = tx.QueryRow(ctx, `SELECT CASE WHEN count(*)=1 THEN min(owner::text) ELSE '' END,
 coalesce(min(zone),'') FROM (
 SELECT c.owner,coalesce(u.settings->>'timezone','America/Los_Angeles') AS zone FROM connections c JOIN users u ON u.id=c.owner
 WHERE c.status='connected' AND c.provider IN('gmail','calendar','github','files')
 GROUP BY c.owner,u.settings HAVING count(DISTINCT c.provider)=4
 ) eligible`).Scan(&owner, &zone)
	if err != nil || owner == "" {
		t.Fatal("read-only sample needs exactly one account connected to all four providers")
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal("could not load the account time zone")
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	rows, err := tx.Query(ctx, `WITH sampled AS (
 SELECT s.id,s.kind,s.title,s.body,s.occurred_at,s.metadata,s.content_hash,s.remote_id,c.id AS connection,c.provider,
 row_number() OVER(PARTITION BY c.provider ORDER BY change.last_change DESC,s.id) AS position
 FROM connections c JOIN sources s ON (s.owner,s.connection)=(c.owner,c.id)
 JOIN LATERAL (SELECT max(e.created_at) AS last_change FROM source_events e
 WHERE (e.owner,e.source)=(s.owner,s.id) AND e.created_at>=now()-interval '7 days') change ON change.last_change IS NOT NULL
 WHERE c.owner=$1 AND c.status='connected' AND c.provider IN('gmail','calendar','github','files') AND NOT s.suppressed
 ) SELECT id,kind,title,body,occurred_at,metadata,content_hash,remote_id,connection,provider
 FROM sampled WHERE position<=100 ORDER BY provider,position`, owner)
	if err != nil {
		t.Fatal("could not sample indexed source revisions")
	}
	sources, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (proactiveSource, error) {
		var s proactiveSource
		var raw []byte
		err := row.Scan(&s.ID, &s.Kind, &s.Title, &s.Body, &s.At, &raw, &s.hash, &s.remote, &s.connection, &s.provider)
		if err == nil {
			err = json.Unmarshal(raw, &s.Meta)
		}
		return s, err
	})
	if err != nil {
		t.Fatal("could not decode indexed source revisions")
	}
	loadTime := time.Since(start)
	classifyStart := time.Now()
	type counters struct{ revisions, bytes, candidates, linkedTasks int }
	totals := map[string]*counters{"calendar": {}, "files": {}, "github": {}, "gmail": {}}
	seen := map[string]bool{}
	var duplicates int
	for _, s := range sources {
		count := totals[s.provider]
		count.revisions++
		count.bytes += len(s.Title) + len(s.Body)
		signals, err := proactiveSourceSignals(ctx, tx, owner, s, start.In(loc), true)
		if err != nil {
			t.Fatal("could not classify an indexed source")
		}
		for _, signal := range signals {
			if seen[signal.key] {
				duplicates++
				continue
			}
			seen[signal.key] = true
			count.candidates++
			if signal.task != "" {
				count.linkedTasks++
			}
		}
	}
	runtime.ReadMemStats(&after)
	t.Logf("read-only shadow: load=%s classify=%s heap_allocated_bytes=%d duplicate_candidates=%d model_calls=0 model_tokens=0",
		loadTime, time.Since(classifyStart), after.TotalAlloc-before.TotalAlloc, duplicates)
	for _, provider := range []string{"calendar", "files", "github", "gmail"} {
		c := totals[provider]
		t.Logf("%s revisions=%d title_and_body_bytes=%d rule_candidates=%d linked_tasks=%d",
			provider, c.revisions, c.bytes, c.candidates, c.linkedTasks)
	}
}
