package execengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"strings"

	"continuum/internal/core"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
)

// FileActionLimit bounds readable/editable local document size in bytes.
const FileActionLimit = 16000

// ValidActionPath reports whether name is a valid document or directory target path inside local files.
func ValidActionPath(name string, directory bool) bool {
	if name == "." || !core.ValidFileFolders([]string{name}) {
		return false
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".txt", ".md", ".markdown", ".json", ".csv", ".log":
		return !directory
	}
	return directory
}

// InFolder reports whether file lies inside folder (or "." root).
func InFolder(file, folder string) bool {
	return folder == "." || strings.HasPrefix(file, folder+"/")
}

// FileReadable reports whether name is inside an explicitly connected read folder for c.
func FileReadable(c core.Connection, name string) bool {
	if !core.FilesOwner(c.Owner) || c.Status != "connected" || os.Getenv("CONTINUUM_FILES_PATH") == "" {
		return false
	}
	if c.Config.Selected == nil {
		return true
	}
	for _, folder := range c.Config.Selected {
		if InFolder(name, folder) {
			return true
		}
	}
	return false
}

// FileWritable reports whether name is inside an explicitly granted write folder for c.
func FileWritable(c core.Connection, name string, destructive bool) bool {
	if !FileReadable(c, name) || os.Getenv("CONTINUUM_FILES_ENABLE_WRITES") != "1" || c.Config.WriteGrant == "" {
		return false
	}
	for folder, allowReplace := range c.Config.WriteFolders {
		if InFolder(name, folder) {
			return !destructive || allowReplace
		}
	}
	return false
}

// FilePermissions updates per-folder local filesystem write grants and rotates the write grant token.
func (s *Service) FilePermissions(w http.ResponseWriter, r *http.Request, owner string) {
	var input struct{ Folders map[string]bool }
	if !core.Decode(w, r, &input) {
		return
	}
	ctx := r.Context()
	if !core.FilesOwner(owner) || len(input.Folders) > 0 && os.Getenv("CONTINUUM_FILES_ENABLE_WRITES") != "1" {
		core.Fail(w, 403, "Enable the explicit filesystem write mount for this account")
		return
	}
	names := make([]string, 0, len(input.Folders))
	for name := range input.Folders {
		names = append(names, name)
	}
	if len(names) > 0 && !core.ValidFileFolders(names) {
		core.Fail(w, 400, "Choose valid, non-overlapping folders")
		return
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		core.Internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var raw []byte
	if err = core.LockOwner(ctx, tx, owner); err == nil {
		err = tx.QueryRow(ctx, "SELECT config FROM connections WHERE owner=$1 AND provider='files' AND status='connected'", owner).Scan(&raw)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		core.Fail(w, 409, "Connect local files first")
		return
	}
	var cfg core.ConnectionConfig
	if err == nil {
		err = json.Unmarshal(raw, &cfg)
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	for _, name := range names {
		if !FileReadable(core.Connection{Owner: owner, Status: "connected", Config: cfg}, path.Join(name, "preview.txt")) {
			core.Fail(w, 403, "Write permissions must be within a selected read folder")
			return
		}
		if _, err = FileDirectoryIdentity(name); err != nil {
			core.Fail(w, 409, "A selected folder could not be opened safely")
			return
		}
	}
	cfg.WriteFolders, cfg.WriteGrant = input.Folders, core.RandomToken()
	raw, _ = json.Marshal(cfg)
	if _, err = tx.Exec(ctx, "UPDATE connections SET config=$2 WHERE owner=$1 AND provider='files'", owner, raw); err == nil {
		_, err = tx.Exec(ctx, "INSERT INTO audit(owner,event) VALUES($1,'Updated local file write permissions')", owner)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	core.Encode(w, 200, true)
}

// FileRead returns the safely inspected contents and version hash of an authorized local document.
func (s *Service) FileRead(w http.ResponseWriter, r *http.Request, owner string) {
	name := r.URL.Query().Get("path")
	snapshot, status, err := s.ReadApprovedDocument(r.Context(), owner, name)
	if err != nil {
		core.Fail(w, status, err.Error())
		return
	}
	core.Encode(w, 200, map[string]string{"path": name, "body": snapshot.Body, "version": snapshot.Version})
}

// ReadApprovedDocument validates permissions and reads a bounded text snapshot from an authorized local folder.
func (s *Service) ReadApprovedDocument(ctx context.Context, owner, name string) (core.FileSnapshot, int, error) {
	if !ValidActionPath(name, false) {
		return core.FileSnapshot{}, 400, errors.New("Choose a supported document path")
	}
	c, err := s.deps.WorkflowConnection(ctx, owner, "files")
	if err != nil || !FileReadable(c, name) {
		return core.FileSnapshot{}, 403, errors.New("Document is outside the selected read folders")
	}
	snapshot, err := InspectActionFile(name)
	if err != nil || snapshot.Version == "" {
		return core.FileSnapshot{}, 409, errors.New("Document is unavailable or cannot be safely read")
	}
	return snapshot, 200, nil
}

// PrepareFileAction validates write grants, seals parent/version hashes, and renders a deterministic diff.
func PrepareFileAction(c core.Connection, tool string, p tools.Action) (tools.Action, error) {
	f := p.File
	if f == nil || !ValidActionPath(f.Path, tool == "file.mkdir") || !FileWritable(c, f.Path, tools.FileDestructive(tool)) {
		return tools.Action{}, errors.New("The file path requires an explicitly authorized folder and operation")
	}
	if tool == "file.rename" || tool == "file.move" {
		if !ValidActionPath(f.Destination, false) || !FileWritable(c, f.Destination, false) ||
			f.Path == f.Destination || !strings.EqualFold(path.Ext(f.Path), path.Ext(f.Destination)) ||
			(tool == "file.rename") != (path.Dir(f.Path) == path.Dir(f.Destination)) {
			return tools.Action{}, errors.New("Choose a new destination of the same document type inside an authorized folder")
		}
	} else if f.Destination != "" {
		return tools.Action{}, errors.New("This operation has one target")
	}
	if len(p.Body) > FileActionLimit || strings.ContainsRune(p.Body, 0) {
		return tools.Action{}, errors.New("Document text is limited to 16,000 bytes and must not contain null bytes")
	}
	f.Grant = c.Config.WriteGrant
	displayRoot := core.Env("CONTINUUM_FILES_DISPLAY_ROOT", os.Getenv("CONTINUUM_FILES_PATH"))
	f.DisplayPath = path.Join(displayRoot, f.Path)
	var err error
	if f.Parent, err = FileDirectoryIdentity(path.Dir(f.Path)); err != nil {
		return tools.Action{}, errors.New("Target directory is unavailable")
	}
	if f.Expected, f.Previous, err = FileBefore(tool, f.Path); err != nil {
		return tools.Action{}, err
	}
	switch tool {
	case "file.create", "file.edit", "file.replace", "file.restore":
		if strings.EqualFold(path.Ext(f.Path), ".json") && !json.Valid([]byte(p.Body)) {
			return tools.Action{}, errors.New("The proposed document is not valid JSON")
		}
		f.Diff = DocumentDiff(f.Previous, p.Body)
		f.Consequence = "Creates a new file. Existing files are protected. A created file can be removed manually."
		if tool != "file.create" {
			f.Consequence = "Replaces the reviewed version atomically. The previous content can be restored with a new approval."
		}
	case "file.rename", "file.move":
		p.Body = ""
		f.DisplayDestination = path.Join(displayRoot, f.Destination)
		if f.DestinationParent, err = FileDirectoryIdentity(path.Dir(f.Destination)); err != nil {
			return tools.Action{}, errors.New("Destination directory is unavailable")
		}
		if _, _, err = FileBefore("file.create", f.Destination); err != nil {
			return tools.Action{}, err
		}
		f.Diff = f.DisplayPath + " → " + f.DisplayDestination
		f.Consequence = "Moves the existing file without overwriting a destination. An approved reverse move can undo it."
	case "file.mkdir":
		p.Body = ""
		f.Diff = "+ " + f.DisplayPath + "/"
		f.Consequence = "Creates an empty directory. It can be removed manually while empty."
	default:
		return tools.Action{}, errors.New("Unsupported file operation")
	}
	return tools.Action{File: f, Body: p.Body}, nil
}

// ValidateApprovedFiles verifies write grants, directory identities, and expected file versions before queueing a file workflow.
func ValidateApprovedFiles(ctx context.Context, tx pgx.Tx, owner, workflow string) error {
	rows, err := tx.Query(ctx, `SELECT r.tool,r.payload,c.config,c.status FROM runs r
 JOIN connections c ON (r.owner,r.connection)=(c.owner,c.id) AND c.provider='files'
 WHERE r.owner=$1 AND r.workflow=$2 AND r.tool LIKE 'file.%' ORDER BY r.workflow_step`, owner, workflow)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var tool string
		var p tools.Action
		c := core.Connection{Owner: owner}
		if err = rows.Scan(&tool, &p, &c.Config, &c.Status); err != nil {
			return err
		}
		f := p.File
		if f == nil || f.Grant != c.Config.WriteGrant || !FileWritable(c, f.Path, tools.FileDestructive(tool)) ||
			f.Destination != "" && !FileWritable(c, f.Destination, false) {
			return errors.New("File permissions changed")
		}
		parent, err := FileDirectoryIdentity(path.Dir(f.Path))
		if err != nil || parent != f.Parent {
			return errors.New("File directory changed")
		}
		expected, _, err := FileBefore(tool, f.Path)
		if err != nil || expected != f.Expected {
			return errors.New("File version changed")
		}
		if f.Destination != "" {
			parent, err = FileDirectoryIdentity(path.Dir(f.Destination))
			if err != nil || parent != f.DestinationParent {
				return errors.New("Destination directory changed")
			}
			if _, _, err = FileBefore("file.create", f.Destination); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

// FileBefore inspects name and verifies its existence matches tool semantics.
func FileBefore(tool, name string) (string, string, error) {
	snapshot, err := InspectActionFile(name)
	if err != nil {
		return "", "", errors.New("Path is occupied or cannot be opened safely")
	}
	if tools.FileDestructive(tool) != (snapshot.Version != "") {
		return "", "", errors.New("Expected a different file state. Review the target path.")
	}
	return snapshot.Version, snapshot.Body, nil
}

// DocumentDiff returns a simple before/after diff string for approval previews.
func DocumentDiff(before, after string) string {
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

// RestoreFileProposal constructs a file.restore proposal referencing a prior verified file run.
func (s *Service) RestoreFileProposal(ctx context.Context, owner, id string, c core.Connection) (tools.Action, error) {
	var raw []byte
	var version string
	err := s.deps.DB.QueryRow(ctx, `SELECT payload,coalesce(outcome->>'version','') FROM runs
 WHERE owner=$1 AND id=$2 AND connection=$3 AND state='verified'
 AND tool IN('file.edit','file.replace','file.restore') AND started_at>now()-interval '30 days'`, owner, id, c.ID).Scan(&raw, &version)
	var prior tools.Action
	if err != nil || version == "" || json.Unmarshal(raw, &prior) != nil || prior.File == nil {
		return tools.Action{}, errors.New("A recent verified previous file version is unavailable")
	}
	p, err := PrepareFileAction(c, "file.restore", tools.Action{File: &tools.FileAction{Path: prior.File.Path, Restores: id}, Body: prior.File.Previous})
	if err != nil {
		return tools.Action{}, err
	}
	if p.File.Expected != version {
		return tools.Action{}, errors.New("The file changed after the original action. Review a new edit instead.")
	}
	return p, nil
}
