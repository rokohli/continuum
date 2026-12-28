package main

import (
	"context"
	"net/http"
	"time"

	"continuum/internal/actions"
	"continuum/internal/core"

	"github.com/jackc/pgx/v5"
)

func filesOwner(owner string) bool                      { return core.FilesOwner(owner) }
func validFileFolders(folders []string) bool            { return core.ValidFileFolders(folders) }
func mountFolders(root string) ([]string, error)        { return actions.MountFolders(root) }
func fileSectionID(name string, part int) string        { return actions.FileSectionID(name, part) }
func fileCheckpoint(checkpoint string) (string, int)    { return actions.FileCheckpoint(checkpoint) }
func fileCheckpointStats(checkpoint string) (string, int64, int64, bool, int) {
	return actions.FileCheckpointStats(checkpoint)
}

var localFileTypes = actions.LocalFileTypes

func (a *app) fileFolders(w http.ResponseWriter, r *http.Request) {
	a.actions().FileFoldersHTTP(w, r, uid(r))
}

func (a *app) connectFiles(w http.ResponseWriter, r *http.Request) {
	a.actions().ConnectFilesHTTP(w, r, uid(r))
}

func (a *app) controlFiles(w http.ResponseWriter, r *http.Request) {
	a.actions().ControlFilesHTTP(w, r, uid(r))
}

func (a *app) indexedFiles(w http.ResponseWriter, r *http.Request) {
	a.actions().IndexedFilesHTTP(w, r, uid(r))
}

func (a *app) hostFileState(w http.ResponseWriter, r *http.Request) {
	a.actions().HostFileStateHTTP(w, r, uid(r))
}

func (a *app) hostSyncFiles(w http.ResponseWriter, r *http.Request) {
	a.actions().HostSyncFilesHTTP(w, r, uid(r))
}

type filesConnector struct{}

func (filesConnector) sync(ctx context.Context, c connection, tok string) (syncBatch, error) {
	return (&app{}).actions().Connector("files").Sync(ctx, c, tok)
}

func ingestFileFacts(ctx context.Context, tx pgx.Tx, owner, id string, s source) error {
	return (&app{}).actions().IngestFileFacts(ctx, tx, owner, id, s)
}

func indexFileSections(ctx context.Context, ext, fileType, name string, raw []byte, at time.Time, hash, checkpoint string, oldCount int, sections *int) ([]source, string, bool, error) {
	return (&app{}).actions().IndexFileSections(ctx, ext, fileType, name, raw, at, hash, checkpoint, oldCount, sections)
}

func validHostFolders(folders []string) ([]string, bool) { return actions.ValidHostFolders(folders) }
func validHostFilePath(filePath string, folders []string) (string, string, bool) {
	return actions.ValidHostFilePath(filePath, folders)
}
