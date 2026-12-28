package main

import (
	"context"
	"net/http"

	"continuum/internal/core"
	"continuum/internal/execengine"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
)

const fileActionLimit = execengine.FileActionLimit

type fileAction = tools.FileAction
type fileSnapshot = core.FileSnapshot

func validActionPath(name string, directory bool) bool {
	return execengine.ValidActionPath(name, directory)
}
func inFolder(file, folder string) bool               { return execengine.InFolder(file, folder) }
func fileReadable(c connection, name string) bool      { return execengine.FileReadable(c, name) }
func fileWritable(c connection, name string, destructive bool) bool {
	return execengine.FileWritable(c, name, destructive)
}

func (a *app) filePermissions(w http.ResponseWriter, r *http.Request) {
	a.exec().FilePermissions(w, r, uid(r))
}

func (a *app) fileRead(w http.ResponseWriter, r *http.Request) {
	a.exec().FileRead(w, r, uid(r))
}

func (a *app) readApprovedDocument(ctx context.Context, owner, name string) (fileSnapshot, int, error) {
	return a.exec().ReadApprovedDocument(ctx, owner, name)
}

func fileActionKind(tool string) bool  { return tools.FileActionKind(tool) }
func fileDestructive(tool string) bool { return tools.FileDestructive(tool) }

func prepareFileAction(c connection, tool string, p action) (action, error) {
	return execengine.PrepareFileAction(c, tool, p)
}

func validateApprovedFiles(ctx context.Context, tx pgx.Tx, owner, workflow string) error {
	return execengine.ValidateApprovedFiles(ctx, tx, owner, workflow)
}

func fileBefore(tool, name string) (string, string, error) { return execengine.FileBefore(tool, name) }
func documentDiff(before, after string) string             { return execengine.DocumentDiff(before, after) }

func (a *app) restoreFileProposal(ctx context.Context, owner, id string, c connection) (action, error) {
	return a.exec().RestoreFileProposal(ctx, owner, id, c)
}
