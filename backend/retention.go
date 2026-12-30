package main

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

func (a *app) enforceRetention(ctx context.Context, j job) error {
	cfg, err := a.loadSettings(ctx, j.owner)
	if err != nil {
		return err
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, j.owner); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM automatic_external_reservations WHERE owner=$1 AND reserved_at<=now()-interval '24 hours'`, j.owner); err != nil {
		return err
	}
	cutoff := time.Now().AddDate(0, 0, -cfg.RetentionDays)
	tag, err := tx.Exec(ctx, `DELETE FROM sources s WHERE s.owner=$1 AND s.id IN(
 SELECT id FROM sources x WHERE x.owner=$1 AND x.occurred_at<$2 AND NOT x.suppressed AND x.kind NOT IN('ai_conversation','ai_summary','local_file','user_note')
 AND NOT EXISTS(SELECT 1 FROM runs r WHERE r.owner=x.owner AND r.source=x.id AND r.state='executing')
 ORDER BY x.occurred_at LIMIT 2000)`, j.owner, cutoff)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		if err = prune(ctx, tx, j.owner); err != nil {
			return err
		}
	}
	next := "6 hours"
	if tag.RowsAffected() == 2000 {
		next = "10 seconds"
	}
	if _, err = tx.Exec(ctx, `UPDATE users SET retention_check_at=now()+$2::interval WHERE id=$1`, j.owner, next); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (a *app) removeConsumedCodingFiles(ctx context.Context) error {
	spool := codingSpool()
	if spool == "" {
		return nil
	}
	entries, err := os.ReadDir(spool)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !uuidRE.MatchString(entry.Name()) {
			continue
		}
		dir := filepath.Join(spool, entry.Name())
		info, err := os.Stat(filepath.Join(dir, "result.json"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if time.Since(info.ModTime()) < time.Minute {
			continue
		}
		var running bool
		if err = a.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE target=$1 AND kind='run' AND active)
 OR $2 AND EXISTS(
  SELECT 1 FROM runs r LEFT JOIN workflows w ON (w.owner,w.id)=(r.owner,r.workflow)
  WHERE r.id=$1 AND r.tool IN('coding.run','coding.apply','browser.inspect','browser.submit') AND r.state='uncertain' AND r.workflow_retries<2
  AND (r.workflow IS NULL OR w.cancelled_at IS NULL)
 )`,
			entry.Name(), time.Since(info.ModTime()) < 24*time.Hour).Scan(&running); err != nil {
			return err
		}
		if !running {
			if err = os.RemoveAll(dir); err != nil {
				return err
			}
		}
	}
	return nil
}
