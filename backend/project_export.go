package main

import (
	"net/http"

	"continuum/internal/memory"
)

const projectExportBytes = memory.ProjectExportBytes

func (a *app) projectExport(w http.ResponseWriter, r *http.Request) {
	a.mem().ProjectExport(w, r, uid(r), sqlID(r))
}

func (a *app) projectRestore(w http.ResponseWriter, r *http.Request) {
	a.mem().ProjectRestore(w, r, uid(r))
}

func projectExportMarkdown(body string) (string, error) {
	return memory.ProjectExportMarkdown(body)
}
