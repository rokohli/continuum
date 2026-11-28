package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var continueImport = errors.New("Import has more work")

type importWork struct {
	provider, inference, model, embedding string
	extract                               bool
	tokenBudget                           int64
	costBudget                            int
}

func (a *app) workImport(ctx context.Context, j job) error {
	var p importWork
	err := a.db.QueryRow(ctx, `UPDATE imports SET status='running',started_at=coalesce(started_at,now())
 WHERE owner=$1 AND id=$2 AND status IN ('queued','running')
 AND EXISTS(SELECT 1 FROM jobs WHERE id=$3 AND lease_token=$4 AND active AND lease_until>now())
 RETURNING provider,extract,inference,model,embedding_model,token_budget,cost_budget`,
		j.owner, j.target, j.id, j.lease).Scan(&p.provider, &p.extract, &p.inference, &p.model, &p.embedding, &p.tokenBudget, &p.costBudget)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	until := time.Now().Add(8 * time.Second)
	for ctx.Err() == nil {
		more, err := a.ingestImportPage(ctx, j, p)
		if err != nil {
			return err
		}
		if !more {
			break
		}
		if time.Now().After(until) {
			return continueImport
		}
	}
	return a.enrichImport(ctx, j, p, until)
}

func activeImport(ctx context.Context, tx pgx.Tx, j job) (bool, error) {
	if err := lockOwner(ctx, tx, j.owner); err != nil {
		return false, err
	}
	var valid bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM imports i JOIN jobs j ON (j.owner,j.target)=(i.owner,i.id)
 WHERE i.owner=$1 AND i.id=$2 AND i.status='running' AND j.id=$3 AND j.lease_token=$4 AND j.active AND j.lease_until>now())`,
		j.owner, j.target, j.id, j.lease).Scan(&valid)
	return valid, err
}

func (a *app) ingestImportPage(ctx context.Context, j job, p importWork) (bool, error) {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	valid, err := activeImport(ctx, tx, j)
	if err != nil || !valid {
		return false, err
	}
	var conversation, id, title, category string
	var ordinal int
	var payload []byte
	var at *time.Time
	err = tx.QueryRow(ctx, `SELECT c.id,c.provider_id,c.title,c.category,coalesce(c.created_at,c.updated_at),p.ordinal,p.payload
 FROM import_pages p JOIN import_conversations c ON (c.owner,c.batch,c.id)=(p.owner,p.batch,p.conversation)
 WHERE p.owner=$1 AND p.batch=$2 AND c.selected ORDER BY p.conversation,p.ordinal LIMIT 1`, j.owner, j.target).
		Scan(&conversation, &id, &title, &category, &at, &ordinal, &payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	data, err := a.unseal(payload, importBinding(j.owner, conversation, ordinal))
	if err != nil {
		return false, errors.New("Could not decrypt staged import data")
	}
	var messages []importedMessage
	if err = json.Unmarshal(data, &messages); err != nil {
		return false, errors.New("Could not read staged import data")
	}
	var connection string
	err = tx.QueryRow(ctx, `INSERT INTO connections(owner,provider,status) VALUES($1,$2,'import')
 ON CONFLICT(owner,provider) DO UPDATE SET status='import' RETURNING id`, j.owner, p.provider).Scan(&connection)
	if err != nil {
		return false, err
	}
	processed, duplicates := 0, 0
	for index, m := range messages {
		if m.Role != "structure" {
			processed++
		}
		duplicate := true
		for part, body := range importChunks(m.Text) {
			exists, err := importSource(ctx, tx, j, connection, conversation, id, title, category, ordinal+index, part, at, m, body)
			if err != nil {
				return false, err
			}
			duplicate = duplicate && exists
		}
		if duplicate && m.Role != "structure" {
			duplicates++
		}
	}
	_, err = tx.Exec(ctx, `DELETE FROM import_pages WHERE owner=$1 AND batch=$2 AND conversation=$3 AND ordinal=$4`, j.owner, j.target, conversation, ordinal)
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE imports SET messages_processed=messages_processed+$3,duplicates=duplicates+$4 WHERE owner=$1 AND id=$2`, j.owner, j.target, processed, duplicates)
	}
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func importChunks(body string) []string {
	const size = 4800
	return splitSourceText(body, size)
}

func splitSourceText(body string, size int) []string {
	chars := []rune(body)
	chunks := []string{}
	for len(chars) > size {
		end := size
		for i := size - 1; i >= size*3/4; i-- {
			if chars[i] == '\n' {
				end = i + 1
				break
			}
		}
		chunks = append(chunks, string(chars[:end]))
		chars = chars[end:]
	}
	return append(chunks, string(chars))
}

func importSource(ctx context.Context, tx pgx.Tx, j job, conn, conversation, providerID, title, category string,
	ordinal, part int, conversationAt *time.Time, m importedMessage, body string) (bool, error) {
	text := m.Text
	m.Text = ""
	identity, _ := json.Marshal([]any{category, providerID, m.ID, m.Node, m.Parent, m.Role, m.Created, m.Updated, m.ContentType, m.ExcludedBranch, m.References, text})
	remote := fmt.Sprintf("%s:%d", digest(identity), part)
	// Keep large provider metadata and attachment pointers on the first chunk.
	if part > 0 {
		m.Metadata = nil
		m.References = nil
	}
	meta, err := json.Marshal(m)
	if err != nil {
		return false, err
	}
	at := m.Created
	if at == nil {
		at = conversationAt
	}
	fallback := time.Unix(0, 0).UTC()
	if at == nil {
		at = &fallback
	}
	h := digest([]byte(body))
	var sourceID string
	err = tx.QueryRow(ctx, `INSERT INTO sources(id,owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT id,$1,$2,$3,$4,$5,$6,'/?view=memory&source='||id,$7,$8,$9 FROM (SELECT gen_random_uuid() id)x
 ON CONFLICT(owner,connection,remote_id) DO NOTHING RETURNING id`, j.owner, conn, remote, "ai_"+category, title, body, *at, safeImportJSON(meta), h).Scan(&sourceID)
	exists := errors.Is(err, pgx.ErrNoRows)
	if exists {
		err = tx.QueryRow(ctx, `SELECT id FROM sources WHERE owner=$1 AND connection=$2 AND remote_id=$3`, j.owner, conn, remote).Scan(&sourceID)
	}
	if err != nil {
		return false, err
	}
	if !exists {
		if _, err = tx.Exec(ctx, `INSERT INTO source_events(owner,source,content_hash) VALUES($1,$2,$3)`, j.owner, sourceID, h); err != nil {
			return false, err
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO import_evidence(owner,batch,conversation,source,ordinal,part) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`,
		j.owner, j.target, conversation, sourceID, ordinal, part)
	return exists, err
}

func (a *app) finishImport(ctx context.Context, j job, status, message string) error {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	valid, err := activeImport(ctx, tx, j)
	if err != nil || !valid {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE imports SET status=$3,error=$4,completed_at=now() WHERE owner=$1 AND id=$2`, j.owner, j.target, status, message)
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, j.owner, "Import "+status+" • "+j.target)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (a *app) enrichImport(ctx context.Context, j job, p importWork, until time.Time) error {
	if !p.extract && p.embedding == "" {
		return a.finishImport(ctx, j, "completed", "")
	}
	reason := ""
	mode := p.inference
	modelID := ""
	if !p.extract {
		mode = "off"
	}
	if mode == "cloud" {
		modelID = "cloud:" + p.model
	}
	if mode == "ollama" {
		if p.model != "" {
			modelID, _ = a.localModelIdentity(ctx, p.model)
		}
		if modelID == "" {
			mode = "off"
			reason = "Local reasoning model unavailable. Rules and search indexing can still run. Retry after configuring Ollama."
		}
	}
	embeddingID := ""
	if p.embedding != "" {
		embeddingID, _ = a.localModelIdentity(ctx, p.embedding)
		if embeddingID == "" {
			reason = strings.TrimSpace(reason + " Local embeddings unavailable. Keyword search is available.")
		}
	}
	for ctx.Err() == nil {
		more, stop, err := a.enrichImportSource(ctx, j, p, mode, modelID, embeddingID)
		if err != nil {
			return err
		}
		if stop != "" {
			return a.finishImport(ctx, j, "paused", stop)
		}
		if !more {
			var failed bool
			err := a.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM import_evidence WHERE owner=$1 AND batch=$2 AND failure<>'')`, j.owner, j.target).Scan(&failed)
			if err != nil {
				return err
			}
			if failed {
				reason = strings.TrimSpace(reason + " Some excerpts could not be processed. Indexed content is available. Retry to resume failed work.")
			}
			if reason != "" {
				return a.finishImport(ctx, j, "pending", reason)
			}
			return a.finishImport(ctx, j, "completed", "")
		}
		if time.Now().After(until) {
			return continueImport
		}
	}
	return ctx.Err()
}
