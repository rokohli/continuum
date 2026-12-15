package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const importListing = `SELECT i.id,i.provider,i.filename,i.status,i.created_at,i.started_at,i.completed_at,i.raw_expires,
 i.error,i.skipped_files,i.messages_processed,i.duplicates,i.input_tokens,i.output_tokens,i.reserved_cents,
 i.embedding_operations,i.failed_attempts,
 (SELECT count(DISTINCT e.source) FROM import_evidence e WHERE (e.owner,e.batch)=(i.owner,i.id) AND e.failure<>'') failures,
 i.extract,i.inference,i.model,i.embedding_model,
 (SELECT count(*) FROM import_conversations c WHERE (c.owner,c.batch)=(i.owner,i.id)) conversations,
 (SELECT count(*) FROM import_conversations c WHERE (c.owner,c.batch)=(i.owner,i.id) AND c.selected) selected,
 (SELECT coalesce(sum(c.messages),0) FROM import_conversations c WHERE (c.owner,c.batch)=(i.owner,i.id) AND c.selected) messages_selected,
 (SELECT count(DISTINCT m.id) FROM import_evidence e JOIN memories m ON (m.owner,m.source)=(e.owner,e.source)
  WHERE (e.owner,e.batch)=(i.owner,i.id) AND m.invalidated_at IS NULL) memories,
 (SELECT count(DISTINCT x.entity) FROM import_evidence e JOIN sources s ON (s.owner,s.id)=(e.owner,e.source) JOIN source_entities x ON (x.owner,x.source)=(e.owner,e.source)
  WHERE (e.owner,e.batch)=(i.owner,i.id) AND NOT s.suppressed AND `+activeRelationship+`) entities,
 (SELECT count(DISTINCT x.task) FROM import_evidence e JOIN task_evidence x ON (x.owner,x.source)=(e.owner,e.source)
  WHERE (e.owner,e.batch)=(i.owner,i.id)) tasks FROM imports i`

func (a *app) importList(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT coalesce(jsonb_agg(to_jsonb(b)),'[]') FROM (`+importListing+
		` WHERE i.owner=$1 ORDER BY i.created_at DESC LIMIT 50 OFFSET $2)b`, uid(r), queryOffset(r))
}

func importBinding(owner, conversation string, ordinal int) string {
	return fmt.Sprintf("import:%s:%s:%d", owner, conversation, ordinal)
}

func queryOffset(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	return max(0, n)
}

func (a *app) importPreview(w http.ResponseWriter, r *http.Request) {
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(2 * time.Minute))
	_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Minute))
	provider, summary := r.URL.Query().Get("provider"), r.URL.Query().Get("summary") == "true"
	if importAdapters[provider] == nil {
		fail(w, 400, "Select ChatGPT or Claude")
		return
	}
	filename := truncate(path.Base(strings.ReplaceAll(r.URL.Query().Get("filename"), "\\", "/")), 255)
	if filename == "." || filename == "/" {
		fail(w, 400, "Missing filename")
		return
	}
	// 0600 temporary spool, unlinked before any content is written.
	file, err := os.CreateTemp("", "continuum-import-*")
	if err != nil {
		internal(w, err)
		return
	}
	defer file.Close()
	if err = os.Remove(file.Name()); err != nil {
		internal(w, err)
		return
	}
	size, err := io.Copy(file, http.MaxBytesReader(w, r.Body, importUploadLimit))
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			fail(w, 413, "Import files must be 256 MiB or smaller")
		} else {
			fail(w, 400, "Could not read the upload")
		}
		return
	}
	ctx, owner := r.Context(), uid(r)
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	var batch string
	err = tx.QueryRow(ctx, `INSERT INTO imports(owner,provider,filename) VALUES($1,$2,$3) RETURNING id`, owner, provider, filename).Scan(&batch)
	if err != nil {
		internal(w, err)
		return
	}
	if days, _ := strconv.Atoi(r.URL.Query().Get("retain")); days > 0 {
		if days > 30 {
			fail(w, 400, "Raw files can be retained for up to 30 days")
			return
		}
		data, err := io.ReadAll(io.NewSectionReader(file, 0, size))
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE imports SET raw=$3,raw_expires=now()+$4*interval '1 day' WHERE owner=$1 AND id=$2`, owner, batch, a.seal(data, owner+":"+batch), days)
		}
		if err != nil {
			internal(w, err)
			return
		}
	}
	count := 0
	var writeErr error
	skipped, err := readExport(file, size, filename, provider, summary, func(c importedConversation) error {
		count++
		if count > 100000 {
			return errors.New("Archive contains more than 100,000 conversations")
		}
		refs, messages := 0, 0
		for _, m := range c.Messages {
			if len(m.References) > 0 || m.Metadata["attachments"] != nil || m.Metadata["files"] != nil {
				refs++
			}
			if m.Role != "structure" {
				messages++
			}
		}
		metadata, err := json.Marshal(c.Metadata)
		if err != nil {
			writeErr = err
			return err
		}
		if c.Metadata == nil {
			metadata = []byte("{}")
		}
		metadata = safeImportJSON(metadata)
		var conversation string
		writeErr = tx.QueryRow(ctx, `INSERT INTO import_conversations
 (owner,batch,provider_id,title,category,created_at,updated_at,current_node,metadata,messages,reference_messages)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id`, owner, batch, c.ID, c.Title, c.Category, c.Created, c.Updated, c.Current, metadata, messages, refs).Scan(&conversation)
		if writeErr != nil {
			return writeErr
		}
		for ordinal := 0; ordinal < len(c.Messages); ordinal += 32 {
			data, err := json.Marshal(c.Messages[ordinal:min(ordinal+32, len(c.Messages))])
			if err != nil {
				writeErr = err
				return err
			}
			if len(data) > 32<<20 {
				return errors.New("A group of messages exceeds the 32 MiB normalized limit")
			}
			_, writeErr = tx.Exec(ctx, `INSERT INTO import_pages(owner,batch,conversation,ordinal,payload) VALUES($1,$2,$3,$4,$5)`,
				owner, batch, conversation, ordinal, a.seal(data, importBinding(owner, conversation, ordinal)))
			if writeErr != nil {
				return writeErr
			}
		}
		return nil
	})
	if writeErr != nil {
		internal(w, writeErr)
		return
	}
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if count == 0 {
		fail(w, 400, "The export contains no conversations or summaries")
		return
	}
	_, err = tx.Exec(ctx, `UPDATE imports SET skipped_files=$3 WHERE owner=$1 AND id=$2`, owner, batch, skipped)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 201, map[string]string{"id": batch})
}

func (a *app) importDetail(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT to_jsonb(b)||jsonb_build_object('items',coalesce((
 SELECT jsonb_agg(to_jsonb(c)) FROM (SELECT id,title,category,created_at,updated_at,messages,reference_messages,selected
 FROM import_conversations WHERE owner=$1 AND batch=$2 AND ($4='' OR category=$4)
 AND (selected OR EXISTS(SELECT 1 FROM imports i WHERE (i.owner,i.id)=(import_conversations.owner,import_conversations.batch) AND i.status='preview'))
 ORDER BY coalesce(updated_at,created_at) DESC NULLS LAST,id LIMIT 100 OFFSET $3)c),'[]')) FROM (`+
		importListing+` WHERE i.owner=$1 AND i.id=$2)b`, uid(r), sqlID(r), queryOffset(r), r.URL.Query().Get("category"))
}

type importOptions struct {
	All                   bool
	Category              string
	Exclude               []string
	Extract, CloudConsent bool
	Inference, Model      string
	TokenBudget           int64
	CostBudget            int
}

func (a *app) importControl(w http.ResponseWriter, r *http.Request) {
	ctx, owner, id := r.Context(), uid(r), sqlID(r)
	action := r.PathValue("action")
	var p importOptions
	cfg := defaults()
	var err error
	if action == "start" || action == "retry" || action == "reprocess" {
		if !decode(w, r, &p) {
			return
		}
		cfg, err = a.loadSettings(ctx, owner)
		if err != nil {
			internal(w, err)
			return
		}
		if p.Inference == "" {
			p.Inference = "off"
		}
		if p.Model == "" {
			p.Model = cfg.Model
		}
		if !modelRE.MatchString(p.Model) || p.TokenBudget < 0 || p.TokenBudget > 1000000000 || p.CostBudget < 0 || p.CostBudget > 1000000 ||
			(p.Inference != "off" && p.Inference != "ollama" && p.Inference != "cloud") ||
			p.Inference == "cloud" && (!p.CloudConsent || !p.Extract || p.Model == "" || p.CostBudget < 1 ||
				p.Model != os.Getenv("CLOUD_MODEL_NAME") || cloudCallCost() < 1) ||
			(p.Category != "" && p.Category != "conversation" && p.Category != "summary") {
			fail(w, 400, "Invalid processing settings or missing cloud consent, credentials, or budget")
			return
		}
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if err = lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	var status string
	err = tx.QueryRow(ctx, `SELECT status FROM imports WHERE owner=$1 AND id=$2 FOR UPDATE`, owner, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "Import not found")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	switch action {
	case "start":
		if status != "preview" {
			fail(w, 409, "This import already started")
			return
		}
		var selected int64
		tag, err := tx.Exec(ctx, `UPDATE import_conversations SET selected=true WHERE owner=$1 AND batch=$2
 AND ($3='' OR category=$3) AND (CASE WHEN $4 THEN NOT(id::text=ANY(coalesce($5::text[],ARRAY[]::text[]))) ELSE id::text=ANY(coalesce($5::text[],ARRAY[]::text[])) END)`,
			owner, id, p.Category, p.All, p.Exclude)
		selected = tag.RowsAffected()
		if err != nil {
			internal(w, err)
			return
		}
		if selected == 0 {
			fail(w, 400, "Select at least one conversation or summary")
			return
		}
		_, err = tx.Exec(ctx, `UPDATE import_conversations SET metadata='{}',title='Excluded',provider_id='',current_node='',created_at=NULL,updated_at=NULL
 WHERE owner=$1 AND batch=$2 AND NOT selected`, owner, id)
		if err != nil {
			internal(w, err)
			return
		}
		_, err = tx.Exec(ctx, `DELETE FROM import_pages p USING import_conversations c
 WHERE (p.owner,p.batch,p.conversation)=(c.owner,c.batch,c.id) AND c.owner=$1 AND c.batch=$2 AND NOT c.selected`, owner, id)
		if err != nil {
			internal(w, err)
			return
		}

	case "retry", "reprocess":
		if status == "preview" || status == "queued" || status == "running" {
			fail(w, 409, "Wait for current processing to finish")
			return
		}
		if _, err = tx.Exec(ctx, `DELETE FROM jobs WHERE owner=$1 AND kind='import' AND target=$2 AND active`, owner, id); err != nil {
			internal(w, err)
			return
		}
		if action == "reprocess" || status == "pending" {
			if _, err = tx.Exec(ctx, `UPDATE import_evidence SET enriched=false,failure='' WHERE owner=$1 AND batch=$2`, owner, id); err != nil {
				internal(w, err)
				return
			}
		}
	case "cancel":
		if status != "running" && status != "queued" {
			fail(w, 409, "This import is not processing")
			return
		}
		_, err = tx.Exec(ctx, `UPDATE imports SET status='cancelled',completed_at=now() WHERE owner=$1 AND id=$2`, owner, id)
	case "delete":
		err = deleteImport(ctx, tx, owner, id)
	default:
		fail(w, 404, "Unknown import action")
		return
	}
	if err == nil && (action == "cancel" || action == "delete") {
		_, err = tx.Exec(ctx, `DELETE FROM jobs WHERE owner=$1 AND kind='import' AND target=$2`, owner, id)
	}
	if err == nil && (action == "start" || action == "retry" || action == "reprocess") {
		_, err = tx.Exec(ctx, `UPDATE imports SET status='queued',extract=$3,inference=$4,model=$5,embedding_model=$6,
 token_budget=$7,cost_budget=$8,completed_at=NULL,error='' WHERE owner=$1 AND id=$2`,
			owner, id, p.Extract, p.Inference, p.Model, cfg.EmbeddingModel, p.TokenBudget, p.CostBudget)
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'import',$2) ON CONFLICT DO NOTHING`, owner, id)
		}
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, fmt.Sprintf("Import %s • %s", action, id))
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if errors.Is(err, errImportInUse) {
		fail(w, 409, err.Error())
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, true)
}

func deleteImport(ctx context.Context, tx pgx.Tx, owner, id string) error {
	var active bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM import_evidence e JOIN runs r ON (r.owner,r.source)=(e.owner,e.source)
 WHERE e.owner=$1 AND e.batch=$2 AND r.state='executing'
 AND NOT EXISTS(SELECT 1 FROM import_evidence other WHERE (other.owner,other.source)=(e.owner,e.source) AND other.batch<>$2))`, owner, id).Scan(&active)
	if err != nil {
		return err
	}
	if active {
		return errImportInUse
	}
	_, err = tx.Exec(ctx, `DELETE FROM sources s WHERE s.owner=$1
 AND EXISTS(SELECT 1 FROM import_evidence e WHERE (e.owner,e.source)=(s.owner,s.id) AND e.batch=$2)
 AND NOT EXISTS(SELECT 1 FROM import_evidence e WHERE (e.owner,e.source)=(s.owner,s.id) AND e.batch<>$2)`, owner, id)
	if err == nil {
		_, err = tx.Exec(ctx, `DELETE FROM imports WHERE owner=$1 AND id=$2`, owner, id)
	}
	if err == nil {
		err = prune(ctx, tx, owner)
	}
	return err
}

var errImportInUse = errors.New("An action using this import is executing")

func (a *app) importedConversation(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT jsonb_build_object('id',c.id,'title',c.title,'category',c.category,'provider',i.provider,
 'provider_id',c.provider_id,'created_at',c.created_at,'updated_at',c.updated_at,'current_node',c.current_node,'metadata',c.metadata,
 'messages',coalesce((SELECT jsonb_agg(to_jsonb(m)) FROM (SELECT s.id,s.body,s.metadata,e.ordinal,e.part FROM import_evidence e
 JOIN sources s ON (s.owner,s.id)=(e.owner,e.source) WHERE e.owner=c.owner AND e.conversation=c.id AND NOT s.suppressed
 ORDER BY e.ordinal,e.part LIMIT 100 OFFSET $3)m),'[]'))
 FROM import_conversations c JOIN imports i ON (i.owner,i.id)=(c.owner,c.batch)
 WHERE c.owner=$1 AND c.id=$2 AND c.selected`, uid(r), sqlID(r), queryOffset(r))
}

func (a *app) importMemories(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT coalesce(jsonb_agg(to_jsonb(m)),'[]') FROM (
 SELECT m.id,m.statement,m.category,m.fact_type,m.decision_state,m.provenance,m.invalidated_at,s.title AS source_title,s.url,d.resolution,d.replacement,
 (SELECT count(*) FROM memories other WHERE other.owner=m.owner AND other.invalidated_at IS NULL AND other.id<>m.id AND
  md5(regexp_replace(lower(btrim(other.statement)),'[[:space:][:punct:]]+',' ','g'))=
  md5(regexp_replace(lower(btrim(m.statement)),'[[:space:][:punct:]]+',' ','g'))) AS corroboration,
 (SELECT neighbor.url FROM embeddings a JOIN embeddings b ON (a.owner,a.model,a.dimensions)=(b.owner,b.model,b.dimensions)
 JOIN sources neighbor ON (neighbor.owner,neighbor.id)=(b.owner,b.source)
 WHERE (a.owner,a.source)=(m.owner,m.source) AND b.source<>a.source AND NOT neighbor.suppressed
 AND neighbor.url<>'' AND EXISTS(SELECT 1 FROM memories o WHERE (o.owner,o.source)=(b.owner,b.source) AND o.invalidated_at IS NULL)
 AND CASE WHEN a.dimensions=b.dimensions THEN (a.value <=> b.value)<.14 ELSE false END
 ORDER BY CASE WHEN a.dimensions=b.dimensions THEN a.value <=> b.value ELSE 1 END LIMIT 1) AS similar
 FROM memories m JOIN sources s ON (s.owner,s.id)=(m.owner,m.source)
 LEFT JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 WHERE m.owner=$1 AND EXISTS(SELECT 1 FROM import_evidence e WHERE (e.owner,e.source)=(m.owner,m.source) AND e.batch=$2)
 ORDER BY s.occurred_at DESC,m.created_at DESC,m.id LIMIT 50 OFFSET $3)m`, uid(r), sqlID(r), queryOffset(r))
}
