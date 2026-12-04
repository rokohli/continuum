package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/jackc/pgx/v5"
)

const fileActionLimit = 16000

type fileAction struct {
	Path               string `json:"path"`
	Destination        string `json:"destination,omitempty"`
	Previous           string `json:"previous"`
	Expected           string `json:"expected"`
	Parent             string `json:"parent"`
	DestinationParent  string `json:"destinationParent,omitempty"`
	Grant              string `json:"grant"`
	DisplayPath        string `json:"displayPath"`
	DisplayDestination string `json:"displayDestination,omitempty"`
	Diff               string `json:"diff"`
	Consequence        string `json:"consequence"`
	Restores           string `json:"restores,omitempty"`
}

type fileSnapshot struct {
	body, version, identity string
	mode                    uint32
}

func validActionPath(name string, directory bool) bool {
	if name == "." || !validFileFolders([]string{name}) {
		return false
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".txt", ".md", ".markdown", ".json", ".csv", ".log":
		return !directory
	}
	return directory
}

func inFolder(file, folder string) bool {
	return folder == "." || strings.HasPrefix(file, folder+"/")
}

func fileReadable(c connection, name string) bool {
	if !filesOwner(c.Owner) || c.Status != "connected" || os.Getenv("CONTINUUM_FILES_PATH") == "" {
		return false
	}
	if c.Config.Selected == nil {
		return true
	}
	for _, folder := range c.Config.Selected {
		if inFolder(name, folder) {
			return true
		}
	}
	return false
}

func fileWritable(c connection, name string, destructive bool) bool {
	if !fileReadable(c, name) || os.Getenv("CONTINUUM_FILES_ENABLE_WRITES") != "1" || c.Config.WriteGrant == "" {
		return false
	}
	for folder, allowReplace := range c.Config.WriteFolders {
		if inFolder(name, folder) {
			return !destructive || allowReplace
		}
	}
	return false
}

func (a *app) filePermissions(w http.ResponseWriter, r *http.Request) {
	var input struct{ Folders map[string]bool }
	if !decode(w, r, &input) {
		return
	}
	ctx, owner := r.Context(), uid(r)
	if !filesOwner(owner) || len(input.Folders) > 0 && os.Getenv("CONTINUUM_FILES_ENABLE_WRITES") != "1" {
		fail(w, 403, "Enable the explicit filesystem write mount for this account")
		return
	}
	names := make([]string, 0, len(input.Folders))
	for name := range input.Folders {
		names = append(names, name)
	}
	if len(names) > 0 && !validFileFolders(names) {
		fail(w, 400, "Choose valid, non-overlapping folders")
		return
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var raw []byte
	if err = lockOwner(ctx, tx, owner); err == nil {
		err = tx.QueryRow(ctx, "SELECT config FROM connections WHERE owner=$1 AND provider='files' AND status='connected'", owner).Scan(&raw)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 409, "Connect local files first")
		return
	}
	var cfg connectionConfig
	if err == nil {
		err = json.Unmarshal(raw, &cfg)
	}
	if err != nil {
		internal(w, err)
		return
	}
	for _, name := range names {
		if !fileReadable(connection{Owner: owner, Status: "connected", Config: cfg}, path.Join(name, "preview.txt")) {
			fail(w, 403, "Write permissions must be within a selected read folder")
			return
		}
		if _, err = fileDirectoryIdentity(name); err != nil {
			fail(w, 409, "A selected folder could not be opened safely")
			return
		}
	}
	cfg.WriteFolders, cfg.WriteGrant = input.Folders, randomToken()
	raw, _ = json.Marshal(cfg)
	if _, err = tx.Exec(ctx, "UPDATE connections SET config=$2 WHERE owner=$1 AND provider='files'", owner, raw); err == nil {
		_, err = tx.Exec(ctx, "INSERT INTO audit(owner,event) VALUES($1,'Updated local file write permissions')", owner)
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

func (a *app) fileRead(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("path")
	snapshot, status, err := a.readApprovedDocument(r.Context(), uid(r), name)
	if err != nil {
		fail(w, status, err.Error())
		return
	}
	encode(w, 200, map[string]string{"path": name, "body": snapshot.body, "version": snapshot.version})
}

func (a *app) readApprovedDocument(ctx context.Context, owner, name string) (fileSnapshot, int, error) {
	if !validActionPath(name, false) {
		return fileSnapshot{}, 400, errors.New("Choose a supported document path")
	}
	c, err := a.workflowConnection(ctx, owner, "files")
	if err != nil || !fileReadable(c, name) {
		return fileSnapshot{}, 403, errors.New("Document is outside the selected read folders")
	}
	snapshot, err := inspectActionFile(name)
	if err != nil || snapshot.version == "" {
		return fileSnapshot{}, 409, errors.New("Document is unavailable or cannot be safely read")
	}
	return snapshot, 200, nil
}

func fileActionKind(tool string) bool {
	return strings.HasPrefix(tool, "file.")
}

func fileDestructive(tool string) bool {
	switch tool {
	case "file.edit", "file.replace", "file.rename", "file.move", "file.restore":
		return true
	}
	return false
}

func prepareFileAction(c connection, tool string, p action) (action, error) {
	f := p.File
	if f == nil || !validActionPath(f.Path, tool == "file.mkdir") || !fileWritable(c, f.Path, fileDestructive(tool)) {
		return action{}, errors.New("The file path requires an explicitly authorized folder and operation")
	}
	if tool == "file.rename" || tool == "file.move" {
		if !validActionPath(f.Destination, false) || !fileWritable(c, f.Destination, false) ||
			f.Path == f.Destination || !strings.EqualFold(path.Ext(f.Path), path.Ext(f.Destination)) ||
			(tool == "file.rename") != (path.Dir(f.Path) == path.Dir(f.Destination)) {
			return action{}, errors.New("Choose a new destination of the same document type inside an authorized folder")
		}
	} else if f.Destination != "" {
		return action{}, errors.New("This operation has one target")
	}
	if len(p.Body) > fileActionLimit || strings.ContainsRune(p.Body, 0) {
		return action{}, errors.New("Document text is limited to 16,000 bytes and must not contain null bytes")
	}
	f.Grant = c.Config.WriteGrant
	displayRoot := env("CONTINUUM_FILES_DISPLAY_ROOT", os.Getenv("CONTINUUM_FILES_PATH"))
	f.DisplayPath = path.Join(displayRoot, f.Path)
	var err error
	if f.Parent, err = fileDirectoryIdentity(path.Dir(f.Path)); err != nil {
		return action{}, errors.New("Target directory is unavailable")
	}
	if f.Expected, f.Previous, err = fileBefore(tool, f.Path); err != nil {
		return action{}, err
	}
	switch tool {
	case "file.create", "file.edit", "file.replace", "file.restore":
		if strings.EqualFold(path.Ext(f.Path), ".json") && !json.Valid([]byte(p.Body)) {
			return action{}, errors.New("The proposed document is not valid JSON")
		}
		f.Diff = documentDiff(f.Previous, p.Body)
		f.Consequence = "Creates a new file. Existing files are protected. A created file can be removed manually."
		if tool != "file.create" {
			f.Consequence = "Replaces the reviewed version atomically. The previous content can be restored with a new approval."
		}
	case "file.rename", "file.move":
		p.Body = ""
		f.DisplayDestination = path.Join(displayRoot, f.Destination)
		if f.DestinationParent, err = fileDirectoryIdentity(path.Dir(f.Destination)); err != nil {
			return action{}, errors.New("Destination directory is unavailable")
		}
		if _, _, err = fileBefore("file.create", f.Destination); err != nil {
			return action{}, err
		}
		f.Diff = f.DisplayPath + " → " + f.DisplayDestination
		f.Consequence = "Moves the existing file without overwriting a destination. An approved reverse move can undo it."
	case "file.mkdir":
		p.Body = ""
		f.Diff = "+ " + f.DisplayPath + "/"
		f.Consequence = "Creates an empty directory. It can be removed manually while empty."
	default:
		return action{}, errors.New("Unsupported file operation")
	}
	return action{File: f, Body: p.Body}, nil
}

func validateApprovedFiles(ctx context.Context, tx pgx.Tx, owner, workflow string) error {
	rows, err := tx.Query(ctx, `SELECT r.tool,r.payload,c.config,c.status FROM runs r
 JOIN connections c ON (r.owner,r.connection)=(c.owner,c.id) AND c.provider='files'
 WHERE r.owner=$1 AND r.workflow=$2 AND r.tool LIKE 'file.%' ORDER BY r.workflow_step`, owner, workflow)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var tool string
		var p action
		c := connection{Owner: owner}
		if err = rows.Scan(&tool, &p, &c.Config, &c.Status); err != nil {
			return err
		}
		f := p.File
		if f == nil || f.Grant != c.Config.WriteGrant || !fileWritable(c, f.Path, fileDestructive(tool)) ||
			f.Destination != "" && !fileWritable(c, f.Destination, false) {
			return errors.New("File permissions changed")
		}
		parent, err := fileDirectoryIdentity(path.Dir(f.Path))
		if err != nil || parent != f.Parent {
			return errors.New("File directory changed")
		}
		expected, _, err := fileBefore(tool, f.Path)
		if err != nil || expected != f.Expected {
			return errors.New("File version changed")
		}
		if f.Destination != "" {
			parent, err = fileDirectoryIdentity(path.Dir(f.Destination))
			if err != nil || parent != f.DestinationParent {
				return errors.New("Destination directory changed")
			}
			if _, _, err = fileBefore("file.create", f.Destination); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

func fileBefore(tool, name string) (string, string, error) {
	snapshot, err := inspectActionFile(name)
	if err != nil {
		return "", "", errors.New("Path is occupied or cannot be opened safely")
	}
	if fileDestructive(tool) != (snapshot.version != "") {
		return "", "", errors.New("Expected a different file state. Review the target path.")
	}
	return snapshot.version, snapshot.body, nil
}

func documentDiff(before, after string) string {
	if before == after {
		return "No content change"
	}
	old, next := strings.SplitAfter(before, "\n"), strings.SplitAfter(after, "\n")
	header := fmt.Sprintf("@@ -1,%d +1,%d @@\n", len(old), len(next))
	var out strings.Builder
	out.WriteString(header)
	for _, lines := range []struct {
		prefix string
		values []string
	}{{"-", old}, {"+", next}} {
		for _, line := range lines.values {
			if line != "" {
				out.WriteString(lines.prefix)
				out.WriteString(line)
				if !strings.HasSuffix(line, "\n") {
					out.WriteByte('\n')
				}
			}
		}
	}
	return out.String()
}

func (a *app) restoreFileProposal(ctx context.Context, owner, id string, c connection) (action, error) {
	var raw []byte
	var version string
	err := a.db.QueryRow(ctx, `SELECT payload,coalesce(outcome->>'version','') FROM runs
 WHERE owner=$1 AND id=$2 AND connection=$3 AND state='verified'
 AND tool IN('file.edit','file.replace','file.restore') AND started_at>now()-interval '30 days'`, owner, id, c.ID).Scan(&raw, &version)
	var prior action
	if err != nil || version == "" || json.Unmarshal(raw, &prior) != nil || prior.File == nil {
		return action{}, errors.New("A recent verified previous file version is unavailable")
	}
	p, err := prepareFileAction(c, "file.restore", action{File: &fileAction{Path: prior.File.Path, Restores: id}, Body: prior.File.Previous})
	if err != nil {
		return action{}, err
	}
	if p.File.Expected != version {
		return action{}, errors.New("The file changed after the original action. Review a new edit instead.")
	}
	return p, nil
}
