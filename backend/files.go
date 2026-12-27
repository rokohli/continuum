package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"continuum/internal/core"

	"github.com/jackc/pgx/v5"
)

func filesOwner(owner string) bool { return core.FilesOwner(owner) }

func mountFolders(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if name == "" || strings.HasPrefix(name, ".") || !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		names = append(names, name)
		if len(names) == 32 {
			break
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		names = []string{"."}
	}
	return names, nil
}

func (a *app) fileFolders(w http.ResponseWriter, r *http.Request) {
	if !filesOwner(uid(r)) || os.Getenv("CONTINUUM_FILES_PATH") == "" {
		fail(w, 403, "Enable a read-only folder for this local account in Compose first")
		return
	}
	folders, err := mountFolders(os.Getenv("CONTINUUM_FILES_PATH"))
	if err != nil {
		fail(w, 409, "The authorized local folder could not be opened")
		return
	}
	encode(w, 200, map[string]any{"folders": folders, "writes": os.Getenv("CONTINUUM_FILES_ENABLE_WRITES") == "1"})
}

func (a *app) connectFiles(w http.ResponseWriter, r *http.Request) {
	owner, ctx := uid(r), r.Context()
	var selection struct{ Selected []string }
	if r.ContentLength != 0 && !decode(w, r, &selection) {
		return
	}
	if !filesOwner(owner) {
		if selection.Selected != nil {
			fail(w, 403, "Enable a read-only folder for this local account in Compose first")
			return
		}
		tx, err := a.db.Begin(ctx)
		if err != nil {
			internal(w, err)
			return
		}
		defer tx.Rollback(ctx)
		if err = lockOwner(ctx, tx, owner); err != nil {
			internal(w, err)
			return
		}
		var hostSync bool
		err = tx.QueryRow(ctx, `SELECT coalesce((config->>'hostSync')::boolean,false) FROM connections WHERE owner=$1 AND provider='files' FOR UPDATE`, owner).Scan(&hostSync)
		if err != nil || !hostSync {
			fail(w, 403, "Enable a read-only folder for this local account in Compose first")
			return
		}
		if _, err := tx.Exec(ctx, `UPDATE connections SET status='connected',error='',sync_warning='' WHERE owner=$1 AND provider='files'`, owner); err != nil {
			internal(w, err)
			return
		}
		if err := tx.Commit(ctx); err != nil {
			internal(w, err)
			return
		}
		encode(w, 200, map[string]bool{"connected": true})
		return
	}
	if selection.Selected != nil && !validFileFolders(selection.Selected) {
		fail(w, 400, "Choose up to 32 distinct, non-overlapping relative folder paths. Use . for the entire mounted folder.")
		return
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	var id string
	var busy bool
	err = tx.QueryRow(ctx, `SELECT id,EXISTS(SELECT 1 FROM runs r JOIN sources s ON (r.owner,r.source)=(s.owner,s.id)
 WHERE s.owner=c.owner AND s.connection=c.id AND r.state='executing') FROM connections c
 WHERE owner=$1 AND provider='files'`, owner).Scan(&id, &busy)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		internal(w, err)
		return
	}
	if busy && selection.Selected != nil {
		fail(w, 409, "An action using file evidence is executing")
		return
	}
	config, _ := json.Marshal(connectionConfig{Selected: selection.Selected})
	err = tx.QueryRow(ctx, `INSERT INTO connections(owner,provider,account,scopes,config)
 VALUES($1,'files','Authorized local folders','Read only',$2) ON CONFLICT(owner,provider)
 DO UPDATE SET status='connected',scopes=excluded.scopes,next_sync=now(),error='',sync_warning='',
 config=CASE WHEN $3 THEN excluded.config ELSE connections.config END RETURNING id`, owner, config, selection.Selected != nil).Scan(&id)
	if err == nil && selection.Selected != nil {
		_, err = tx.Exec(ctx, `WITH kept AS(
 SELECT coalesce(jsonb_object_agg(entry.key,entry.value),'{}') cursor FROM connections c
 CROSS JOIN LATERAL jsonb_each(c.cursor) entry WHERE c.owner=$1 AND c.id=$2
 AND EXISTS(SELECT 1 FROM unnest($3::text[]) folder WHERE folder='.' OR strpos(entry.key,folder||'/')=1)
 ), updated AS(UPDATE connections SET cursor=kept.cursor FROM kept WHERE owner=$1 AND id=$2)
 DELETE FROM sources s WHERE owner=$1 AND connection=$2 AND NOT suppressed
 AND NOT EXISTS(SELECT 1 FROM unnest($3::text[]) folder
 WHERE folder='.' OR strpos(s.metadata->>'FilePath',folder||'/')=1)`, owner, id, selection.Selected)
		if err == nil {
			err = prune(ctx, tx, owner)
		}
	}
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL
 WHERE owner=$1 AND target=$2 AND kind='sync' AND active`, owner, id)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'sync',$2) ON CONFLICT DO NOTHING`, owner, id)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,'Configured authorized local folder indexing')`, owner)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, map[string]bool{"connected": true})
}

func validFileFolders(folders []string) bool {
	if len(folders) == 0 || len(folders) > 32 {
		return false
	}
	for i, folder := range folders {
		if !fs.ValidPath(folder) || len(folder) > 512 || strings.ContainsAny(folder, "\\\x00\r\n") {
			return false
		}
		if folder != "." {
			for _, part := range strings.Split(folder, "/") {
				if strings.HasPrefix(part, ".") {
					return false
				}
			}
		}
		for _, other := range folders[:i] {
			if folder == other || folder == "." || other == "." || strings.HasPrefix(folder, other+"/") || strings.HasPrefix(other, folder+"/") {
				return false
			}
		}
	}
	return true
}

func (a *app) controlFiles(w http.ResponseWriter, r *http.Request) {
	ctx, owner := r.Context(), uid(r)
	reindex := strings.HasSuffix(r.URL.Path, "/reindex")
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	var id string
	var rawCfg []byte
	err = tx.QueryRow(ctx, `SELECT id,config FROM connections WHERE owner=$1 AND provider='files' AND status IN('connected','paused') FOR UPDATE`, owner).Scan(&id, &rawCfg)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "Local files connection not found")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	var cfg connectionConfig
	_ = json.Unmarshal(rawCfg, &cfg)
	if reindex && !cfg.HostSync && !filesOwner(owner) {
		fail(w, 403, "The local folder mount is not authorized for this account")
		return
	}
	err = tx.QueryRow(ctx, `WITH changed AS(UPDATE connections SET
 status=CASE WHEN $2 THEN status ELSE 'paused' END, error='',sync_warning='',
 next_sync=CASE WHEN $2 THEN now() ELSE next_sync END,
 cursor=CASE WHEN $2 AND NOT $3 THEN coalesce((SELECT jsonb_object_agg(key,'reset:'||regexp_replace(value,'^.*:',''))
 FROM jsonb_each_text(cursor)), '{}') ELSE cursor END
 WHERE owner=$1 AND id=$4 RETURNING id),
 cancelled AS(UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL
 WHERE owner=$1 AND kind='sync' AND active AND target IN(SELECT id FROM changed))
 SELECT id FROM changed`, owner, reindex, cfg.HostSync, id).Scan(&id)
	if err == nil && reindex && !cfg.HostSync {
		_, err = tx.Exec(ctx, `INSERT INTO jobs(owner,kind,target) SELECT owner,'sync',id FROM connections
 WHERE owner=$1 AND id=$2 AND status='connected' ON CONFLICT DO NOTHING`, owner, id)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, true)
}

func (a *app) indexedFiles(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT coalesce(jsonb_agg(to_jsonb(f) ORDER BY f.path),'[]') FROM (
 SELECT s.metadata->>'FilePath' path, min(s.metadata->>'FileType') type,
 max(s.occurred_at) modified_at, (array_agg(s.id ORDER BY (s.metadata->>'FileSection')::int,s.id))[1] source, count(*) sections
 FROM sources s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 WHERE s.owner=$1 AND c.provider='files' AND NOT s.suppressed
 GROUP BY s.metadata->>'FilePath' ORDER BY path LIMIT 100 OFFSET $2) f`, uid(r), queryOffset(r))
}

type filesConnector struct{}

func (filesConnector) options(context.Context, connection, string) ([]sourceOption, error) {
	return []sourceOption{}, nil
}

const (
	maxFileBytes     = 8 << 20
	maxTextBytes     = 256 << 10
	maxFileScanBytes = 128 << 20
	maxFileEntries   = 10000
	maxFileSections  = 2500
)

var localFileTypes = map[string]string{
	".txt": "text", ".log": "text", ".csv": "csv", ".md": "markdown", ".markdown": "markdown",
	".pdf": "pdf", ".json": "json",
	".go": "code", ".py": "code", ".js": "code", ".jsx": "code", ".ts": "code", ".tsx": "code",
	".rs": "code", ".java": "code", ".kt": "code", ".swift": "code", ".c": "code", ".h": "code",
	".cpp": "code", ".cs": "code", ".rb": "code", ".php": "code", ".sql": "code", ".sh": "code",
}

func approvedFileRoot(root *os.Root, folder string) (*os.Root, error) {
	parent := root
	for _, part := range strings.Split(folder, "/") {
		info, err := parent.Lstat(part)
		if err != nil || !info.IsDir() {
			if parent != root {
				parent.Close()
			}
			if errors.Is(err, fs.ErrNotExist) {
				return nil, fs.ErrNotExist
			}
			return nil, errors.New("An approved folder is unreadable or has been replaced")
		}
		child, err := parent.OpenRoot(part)
		if parent != root {
			parent.Close()
		}
		if err != nil {
			return nil, errors.New("Could not open an approved folder")
		}
		actual, err := child.Stat(".")
		if err != nil || !os.SameFile(info, actual) {
			child.Close()
			return nil, errors.New("An approved folder changed during the scan")
		}
		parent = child
	}
	return parent, nil
}

func fileSectionID(name string, part int) string {
	return digest([]byte(name)) + ":" + strconv.Itoa(part)
}

func fileCheckpoint(checkpoint string) (string, int) {
	i := strings.LastIndexByte(checkpoint, ':')
	if i < 0 {
		return "", 0
	}
	n, _ := strconv.Atoi(checkpoint[i+1:])
	return checkpoint[:i], n
}

func fileCheckpointStats(checkpoint string) (hashPrefix string, mtimeNano, size int64, hasSize bool, count int) {
	prefix, count := fileCheckpoint(checkpoint)
	if !strings.HasPrefix(prefix, "v2-") {
		return prefix, 0, 0, false, count
	}
	parts := strings.Split(prefix, ":")
	switch len(parts) {
	case 2:
		mtimeNano, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return prefix, 0, 0, false, count
		}
		return parts[0], mtimeNano, 0, false, count
	case 3:
		mtimeNano, err1 := strconv.ParseInt(parts[1], 10, 64)
		size, err2 := strconv.ParseInt(parts[2], 10, 64)
		if err1 != nil || err2 != nil || size < 0 {
			return prefix, 0, 0, false, count
		}
		return parts[0], mtimeNano, size, true, count
	default:
		return prefix, 0, 0, false, count
	}
}

func (filesConnector) sync(ctx context.Context, c connection, _ string) (syncBatch, error) {
	if c.Config.HostSync && os.Getenv("CONTINUUM_FILES_PATH") == "" {
		return syncBatch{Cursor: c.Cursor}, nil
	}
	if !filesOwner(c.Owner) || os.Getenv("CONTINUUM_FILES_PATH") == "" {
		return syncBatch{}, errors.New("Configure the read-only folder and its local account before syncing")
	}
	root, err := os.OpenRoot(os.Getenv("CONTINUUM_FILES_PATH"))
	if err != nil {
		return syncBatch{}, errors.New("The authorized local folder could not be opened")
	}
	defer root.Close()

	folders := c.Config.Selected
	if folders == nil {
		folders = []string{"."}
	}
	if !validFileFolders(folders) {
		return syncBatch{}, errors.New("Invalid approved folder configuration")
	}
	b := syncBatch{Cursor: map[string]string{}}
	entries, skipped, scanned, sections := 0, 0, 0, 0
	scan := func(folder string, approved *os.Root) error {
		return fs.WalkDir(approved.FS(), ".", func(relative string, entry fs.DirEntry, err error) error {
			if err != nil {
				return errors.New("Could not read all of the authorized folder")
			}
			if err = ctx.Err(); err != nil {
				return err
			}
			entries++
			if entries > maxFileEntries {
				return errors.New("The folder exceeds 10,000 entries. Select a narrower folder.")
			}
			if relative == "." {
				return nil
			}
			if strings.HasPrefix(entry.Name(), ".") {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			name := path.Join(folder, relative)
			ext := strings.ToLower(path.Ext(name))
			fileType := localFileTypes[ext]
			if !entry.Type().IsRegular() || fileType == "" {
				return nil
			}
			if !utf8.ValidString(name) {
				skipped++
				return nil
			}
			// Fast stat path: skip reading and SHA-256 hashing when size and nanosecond mtime match the saved cursor.
			if prevCursor := c.Cursor[name]; prevCursor != "" {
				if info, statErr := approved.Lstat(relative); statErr == nil && info.Mode().IsRegular() {
					if info.Size() > maxFileBytes {
						skipped++
						return nil
					}
					_, prevMtime, prevSize, hasSize, oldCount := fileCheckpointStats(prevCursor)
					if hasSize && oldCount != 0 && info.Size() == prevSize && info.ModTime().UnixNano() == prevMtime {
						scanned += int(info.Size())
						if scanned > maxFileScanBytes {
							return errors.New("Supported files exceed 128 MiB. Select a narrower folder.")
						}
						b.Cursor[name] = prevCursor
						sections += max(0, oldCount)
						if oldCount < 0 {
							skipped++
						}
						return nil
					}
				}
			}
			raw, at, err := readLocalFile(approved, relative)
			if err != nil {
				return err
			}
			if raw == nil {
				skipped++
				return nil
			}
			scanned += len(raw)
			if scanned > maxFileScanBytes {
				return errors.New("Supported files exceed 128 MiB. Select a narrower folder.")
			}
			hash := digest(raw)
			prior, _, _, _, oldCount := fileCheckpointStats(c.Cursor[name])
			// Keep the "v2-<hash>:<mtime>:<size>" prefix compatible with workflow_execution.go LIKE 'v2-<hash>:%'.
			checkpoint := "v2-" + hash + ":" + strconv.FormatInt(at.UnixNano(), 10) + ":" + strconv.FormatInt(int64(len(raw)), 10)
			if "v2-"+hash == prior {
				// Upgrade legacy cursor without size if content hash and mtime match, or check exact mtime too.
				_, prevMtime, _, _, _ := fileCheckpointStats(c.Cursor[name])
				if prevMtime == at.UnixNano() {
					b.Cursor[name] = checkpoint + ":" + strconv.Itoa(oldCount)
					sections += max(0, oldCount)
					if oldCount < 0 {
						skipped++
					}
					return nil
				}
			}
			items, cursorValue, fileSkipped, err := indexFileSections(ctx, ext, fileType, name, raw, at, hash, checkpoint, oldCount, &sections)
			if err != nil {
				return err
			}
			if fileSkipped {
				skipped++
			}
			b.Cursor[name] = cursorValue
			b.Sources = append(b.Sources, items...)
			return nil
		})
	}
	for _, folder := range folders {
		approved, err := approvedFileRoot(root, folder)
		if errors.Is(err, fs.ErrNotExist) {
			skipped++
			continue
		}
		if err != nil {
			return syncBatch{}, err
		}
		err = scan(folder, approved)
		approved.Close()
		if err != nil {
			return syncBatch{}, err
		}
	}
	if sections > maxFileSections {
		return syncBatch{}, errors.New("The folder exceeds 2,500 text sections. Select a narrower folder.")
	}
	for name, previous := range c.Cursor {
		if _, present := b.Cursor[name]; present {
			continue
		}
		_, count := fileCheckpoint(previous)
		for part := 0; part < count; part++ {
			b.Sources = append(b.Sources, source{ID: fileSectionID(name, part), Deleted: true})
		}
	}
	if skipped > 0 {
		b.Warning = fmt.Sprintf("Skipped %d unreadable, oversized, empty, or textless files.", skipped)
	}
	return b, nil
}

func readLocalFile(root *os.Root, name string) ([]byte, time.Time, error) {
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, time.Time{}, errors.New("A local file changed during the scan. Retry the sync.")
	}
	if info.Size() > maxFileBytes {
		return nil, info.ModTime(), nil
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, time.Time{}, errors.New("Could not open a file in the authorized folder")
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil || !os.SameFile(info, before) || !before.Mode().IsRegular() || before.Size() != info.Size() {
		return nil, time.Time{}, errors.New("A local file changed during the scan. Retry the sync.")
	}
	raw := make([]byte, before.Size()+1)
	n, err := io.ReadFull(file, raw)
	after, statErr := file.Stat()
	if err != io.EOF && err != io.ErrUnexpectedEOF || statErr != nil || int64(n) != before.Size() ||
		after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return nil, time.Time{}, errors.New("Could not read a stable snapshot of a local file")
	}
	return raw[:n], after.ModTime(), nil
}

func localFileText(ctx context.Context, ext string, raw []byte) (string, error) {
	if ext == ".pdf" {
		if _, err := exec.LookPath("pdftotext"); err != nil {
			return "", errors.New("Install pdftotext to index PDF files")
		}
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "pdftotext", "-enc", "UTF-8", "-", "-")
		cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
		cmd.Stdin = bytes.NewReader(raw)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return "", err
		}
		if err = cmd.Start(); err != nil {
			return "", err
		}
		raw, err = io.ReadAll(io.LimitReader(stdout, maxTextBytes+1))
		_ = stdout.Close()
		if waitErr := cmd.Wait(); waitErr != nil || err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", nil
		}
	}
	if len(raw) > maxTextBytes || !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return "", nil
	}
	if ext == ".json" && !json.Valid(raw) || strings.TrimSpace(string(raw)) == "" {
		return "", nil
	}
	return string(raw), nil
}

func ingestFileFacts(ctx context.Context, tx pgx.Tx, owner, id string, s source) error {
	_, err := tx.Exec(ctx, `WITH cancelled AS (
 UPDATE runs SET state='cancelled' WHERE owner=$1 AND source=$2 AND state IN('approval','queued') RETURNING id
 ) INSERT INTO run_events(owner,run,stage,data)
 SELECT $1,id,'cancelled','{"reason":"Local file evidence changed"}'::jsonb FROM cancelled`, owner, id)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `WITH tasks AS (DELETE FROM task_evidence WHERE owner=$1 AND source=$2),
 entities AS (DELETE FROM source_entities WHERE owner=$1 AND source=$2 AND relationship NOT IN('confirmed','excluded'))
 UPDATE memories SET invalidated_at=now()
 WHERE owner=$1 AND source=$2 AND invalidated_at IS NULL AND provenance<>'user'`, owner, id); err != nil {
		return err
	}
	if projectName.MatchString(s.Meta.FileProject) {
		if err = linkImportProject(ctx, tx, owner, id, s.Meta.FileProject, "import"); err != nil {
			return err
		}
	}
	if s.Meta.FileType == "code" || s.Meta.FileType == "json" {
		return nil
	}
	facts := s.Meta.ProjectFacts
	if s.Meta.ProjectNote == "" {
		facts = ruleImportFacts("summary", s.Body, "Project: "+s.Meta.FileProject)
	}
	for _, fact := range facts {
		if err = storeImportFact(ctx, tx, owner, id, "rules/files-1", fact, "files"); err != nil {
			return err
		}
	}
	return nil
}

func indexFileSections(ctx context.Context, ext, fileType, name string, raw []byte, at time.Time, hash, checkpoint string, oldCount int, sections *int) ([]source, string, bool, error) {
	body, err := localFileText(ctx, ext, raw)
	if err != nil {
		return nil, "", false, err
	}
	var out []source
	if body == "" {
		for part := 0; part < oldCount; part++ {
			out = append(out, source{ID: fileSectionID(name, part), Deleted: true})
		}
		return out, checkpoint + ":-1", true, nil
	}
	pages := []string{body}
	if fileType == "pdf" {
		pages = strings.Split(body, "\f")
	}
	project := ""
	var note *fileNote
	projectNote := ""
	var projectFacts []projectFactAt
	if fileType == "markdown" {
		note = readFileNote(body)
		if note != nil {
			_, content := noteFrontmatter(body)
			bodyProject, bodyConflict := explicitImportProjectStatus(strings.ReplaceAll(content, "\f", "\n"))
			fmProject, fmConflict := "", false
			if len(note.Properties["project"]) > 1 || len(note.Properties["repository"]) > 1 {
				fmConflict = true
			} else if len(note.Properties["project"]) == 1 {
				label := note.Properties["project"][0]
				if !projectName.MatchString(label) || (len(note.Properties["repository"]) == 1 && !strings.EqualFold(note.Properties["repository"][0], label)) {
					fmConflict = true
				} else {
					fmProject = label
				}
			} else if len(note.Properties["repository"]) == 1 {
				label := note.Properties["repository"][0]
				if !validRepo(label) {
					fmConflict = true
				} else {
					fmProject = label
				}
			}
			if !fmConflict && !bodyConflict {
				switch {
				case fmProject != "" && bodyProject != "" && !strings.EqualFold(fmProject, bodyProject):
					project = ""
				case fmProject != "":
					project = fmProject
					if len(note.Properties["project"]) == 1 {
						if modes := note.Properties["project_memory"]; len(modes) == 1 && (modes[0] == "decisions" || modes[0] == "backlog") {
							projectNote = modes[0]
							projectFacts = projectNoteFacts(body, project, projectNote)
						}
					}
				default:
					project = bodyProject
				}
			}
		} else {
			project = explicitImportProject(strings.ReplaceAll(body, "\f", "\n"))
		}
	} else {
		project = explicitImportProject(strings.ReplaceAll(body, "\f", "\n"))
	}
	part := 0
	for page, text := range pages {
		if strings.TrimSpace(text) == "" {
			continue
		}
		offset := 0
		for _, chunk := range splitProjectNoteSections(text, projectFacts, 2000) {
			*sections++
			if *sections > maxFileSections {
				return nil, "", false, errors.New("The folder exceeds 2,500 text sections. Select a narrower folder.")
			}
			meta := metadata{FilePath: name, FileSection: part + 1, FileProject: project, FileType: fileType, FileHash: hash, FileStart: offset, FileEnd: offset + len(chunk)}
			meta.ProjectNote = projectNote
			for len(projectFacts) > 0 && projectFacts[0].start < meta.FileEnd {
				meta.ProjectFacts = append(meta.ProjectFacts, projectFacts[0].fact)
				projectFacts = projectFacts[1:]
			}
			if part == 0 {
				meta.FileNote = note
			}
			if fileType == "pdf" {
				meta.FilePage = page + 1
			}
			out = append(out, source{ID: fileSectionID(name, part), Kind: "local_file", Title: name, Body: chunk, At: at, Meta: meta})
			offset += len(chunk)
			part++
		}
	}
	for ; part < oldCount; part++ {
		out = append(out, source{ID: fileSectionID(name, part), Deleted: true})
	}
	return out, checkpoint + ":" + strconv.Itoa(part), false, nil
}

func validHostFolders(folders []string) ([]string, bool) {
	if len(folders) == 0 || len(folders) > 32 {
		return nil, false
	}
	out := make([]string, len(folders))
	for i, folder := range folders {
		folder = strings.TrimRight(strings.TrimSpace(folder), "/")
		if folder == "" || !strings.HasPrefix(folder, "/") || len(folder) > 512 ||
			strings.ContainsAny(folder, "\\\x00\r\n") || path.Clean(folder) != folder || !utf8.ValidString(folder) {
			return nil, false
		}
		for _, part := range strings.Split(strings.TrimPrefix(folder, "/"), "/") {
			if part == ".." {
				return nil, false
			}
		}
		for _, prev := range out[:i] {
			if folder == prev || strings.HasPrefix(folder, prev+"/") || strings.HasPrefix(prev, folder+"/") {
				return nil, false
			}
		}
		out[i] = folder
	}
	return out, true
}

func validHostFilePath(filePath string, folders []string) (string, string, bool) {
	filePath = strings.TrimSpace(filePath)
	if !strings.HasPrefix(filePath, "/") || len(filePath) > 1024 ||
		strings.ContainsAny(filePath, "\\\x00\r\n") || path.Clean(filePath) != filePath || !utf8.ValidString(filePath) {
		return "", "", false
	}
	for _, folder := range folders {
		if !strings.HasPrefix(filePath, folder+"/") {
			continue
		}
		rel := strings.TrimPrefix(filePath, folder+"/")
		if rel == "" || !fs.ValidPath(rel) {
			return "", "", false
		}
		for _, part := range strings.Split(rel, "/") {
			if strings.HasPrefix(part, ".") {
				return "", "", false
			}
		}
		ext := strings.ToLower(path.Ext(filePath))
		fileType := localFileTypes[ext]
		if fileType == "" {
			return "", "", false
		}
		return ext, fileType, true
	}
	return "", "", false
}

func (a *app) hostFileState(w http.ResponseWriter, r *http.Request) {
	var rawConfig, rawCursor []byte
	err := a.db.QueryRow(r.Context(), `SELECT config,cursor FROM connections WHERE owner=$1 AND provider='files'`, uid(r)).Scan(&rawConfig, &rawCursor)
	if errors.Is(err, pgx.ErrNoRows) {
		encode(w, 200, map[string]any{"hostSync": false, "folders": []string{}, "cursor": map[string]string{}})
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	var cfg connectionConfig
	var cursor map[string]string
	_ = json.Unmarshal(rawConfig, &cfg)
	_ = json.Unmarshal(rawCursor, &cursor)
	if !cfg.HostSync {
		encode(w, 200, map[string]any{"hostSync": false, "folders": []string{}, "cursor": map[string]string{}})
		return
	}
	if cfg.Selected == nil {
		cfg.Selected = []string{}
	}
	if cursor == nil {
		cursor = map[string]string{}
	}
	encode(w, 200, map[string]any{"hostSync": true, "folders": cfg.Selected, "cursor": cursor})
}

func (a *app) hostSyncFiles(w http.ResponseWriter, r *http.Request) {
	ctx, owner := r.Context(), uid(r)
	if filesOwner(owner) && os.Getenv("CONTINUUM_FILES_PATH") != "" {
		fail(w, 409, "This account uses a container folder mount. Manage folders with Choose folders.")
		return
	}
	var input struct {
		Folders      []string `json:"folders"`
		Prune        bool     `json:"prune,omitempty"`
		KeepExisting bool     `json:"keepExisting,omitempty"`
		KeepPaths    []string `json:"keepPaths,omitempty"`
		Files        []struct {
			Path          string `json:"path"`
			ModifiedNanos int64  `json:"modifiedNanos"`
			ContentBase64 string `json:"contentBase64,omitempty"`
			Deleted       bool   `json:"deleted,omitempty"`
		} `json:"files"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil || dec.Decode(new(any)) != io.EOF {
		fail(w, 400, "Invalid host folder sync payload")
		return
	}
	folders, ok := validHostFolders(input.Folders)
	if !ok || len(input.Files) > 500 || len(input.KeepPaths) > maxFileEntries {
		fail(w, 400, "Provide up to 32 valid non-overlapping local folders")
		return
	}
	settingsCfg, err := a.loadSettings(ctx, owner)
	if err != nil {
		internal(w, err)
		return
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	var connID string
	var rawCursor []byte
	var busy bool
	err = tx.QueryRow(ctx, `SELECT id,cursor,EXISTS(SELECT 1 FROM runs r JOIN sources s ON (r.owner,r.source)=(s.owner,s.id)
 WHERE s.owner=c.owner AND s.connection=c.id AND r.state='executing') FROM connections c WHERE owner=$1 AND provider='files' FOR UPDATE`, owner).Scan(&connID, &rawCursor, &busy)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		internal(w, err)
		return
	}
	if busy {
		fail(w, 409, "An action using file evidence is executing")
		return
	}
	cursor := map[string]string{}
	if len(rawCursor) > 0 {
		_ = json.Unmarshal(rawCursor, &cursor)
	}
	cfgBytes, _ := json.Marshal(connectionConfig{Selected: folders, HostSync: true})
	err = tx.QueryRow(ctx, `INSERT INTO connections(owner,provider,account,scopes,config,status,last_sync,next_sync,error,sync_warning)
 VALUES($1,'files','Mac local folders','Read only (Mac sync)',$2,'connected',now(),now()+interval '20 minutes','','')
 ON CONFLICT(owner,provider) DO UPDATE SET account=excluded.account,scopes=excluded.scopes,config=excluded.config,
 status='connected',last_sync=now(),next_sync=now()+interval '20 minutes',error='',sync_warning='' RETURNING id`, owner, cfgBytes).Scan(&connID)
	if err != nil {
		internal(w, err)
		return
	}

	sections := 0
	for p, entry := range cursor {
		_, _, valid := validHostFilePath(p, folders)
		if valid {
			_, cnt := fileCheckpoint(entry)
			sections += max(0, cnt)
		}
	}
	indexed, skipped := 0, 0
	for _, f := range input.Files {
		ext, fileType, valid := validHostFilePath(f.Path, folders)
		if !valid {
			fail(w, 400, "File path is outside the selected folders or unsupported")
			return
		}
		_, oldCount := fileCheckpoint(cursor[f.Path])
		if f.Deleted {
			delete(cursor, f.Path)
			for part := 0; part < oldCount; part++ {
				if err = ingest(ctx, tx, owner, connID, "files", settingsCfg.Timezone, source{ID: fileSectionID(f.Path, part), Deleted: true}); err != nil {
					internal(w, err)
					return
				}
			}
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(f.ContentBase64)
		if err != nil || len(raw) > maxFileBytes {
			fail(w, 400, "Invalid or oversized file content")
			return
		}
		at := time.Now().UTC()
		if f.ModifiedNanos > 0 {
			at = time.Unix(0, f.ModifiedNanos).UTC()
		}
		hash := digest(raw)
		prior, _ := fileCheckpoint(cursor[f.Path])
		checkpoint := "v2-" + hash + ":" + strconv.FormatInt(at.UnixNano(), 10)
		if checkpoint == prior {
			continue
		}
		sections -= max(0, oldCount)
		items, cursorVal, fileSkipped, err := indexFileSections(ctx, ext, fileType, f.Path, raw, at, hash, checkpoint, oldCount, &sections)
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		if fileSkipped {
			skipped++
		} else {
			indexed++
		}
		cursor[f.Path] = cursorVal
		for _, item := range items {
			if err = ingest(ctx, tx, owner, connID, "files", settingsCfg.Timezone, item); err != nil {
				internal(w, err)
				return
			}
		}
	}

	if input.KeepExisting || input.Prune {
		keepSet := map[string]bool{}
		if input.Prune && !input.KeepExisting {
			if len(input.KeepPaths) > 0 {
				for _, p := range input.KeepPaths {
					keepSet[p] = true
				}
			} else {
				for _, f := range input.Files {
					if !f.Deleted {
						keepSet[f.Path] = true
					}
				}
			}
		}
		for p, entry := range cursor {
			_, _, inFolders := validHostFilePath(p, folders)
			if !inFolders || (input.Prune && !input.KeepExisting && !keepSet[p]) {
				_, oldCount := fileCheckpoint(entry)
				delete(cursor, p)
				for part := 0; part < oldCount; part++ {
					if err = ingest(ctx, tx, owner, connID, "files", settingsCfg.Timezone, source{ID: fileSectionID(p, part), Deleted: true}); err != nil {
						internal(w, err)
						return
					}
				}
			}
		}
	}
	if err = prune(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	nextCursor, _ := json.Marshal(cursor)
	if _, err = tx.Exec(ctx, `UPDATE connections SET cursor=$3 WHERE owner=$1 AND id=$2`, owner, connID, nextCursor); err != nil {
		internal(w, err)
		return
	}
	if settingsCfg.EmbeddingModel != "" {
		if err = enqueueConnectionEmbedJobTx(ctx, tx, owner, connID); err != nil {
			internal(w, err)
			return
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,'Synced Mac local folders')`, owner); err != nil {
		internal(w, err)
		return
	}
	if err = tx.Commit(ctx); err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, map[string]any{"connected": true, "indexed": indexed, "skipped": skipped, "folders": folders})
}
