//go:build linux

package main

import "continuum/internal/execengine"

func fileDirectoryIdentity(name string) (string, error)   { return execengine.FileDirectoryIdentity(name) }
func inspectActionFile(name string) (fileSnapshot, error) { return execengine.InspectActionFile(name) }

type fileExecution struct {
	inner *execengine.FileExecution
	stage string
}

func openFileExecution(r runRecord) (*fileExecution, error) {
	inner, err := execengine.OpenFileExecution(r)
	if err != nil {
		return nil, err
	}
	return &fileExecution{inner: inner, stage: inner.StageName()}, nil
}

func (ex *fileExecution) close()                           { ex.inner.Close() }
func (ex *fileExecution) stageFile(r runRecord) (string, error) { return ex.inner.StageFile(r) }
func (ex *fileExecution) apply(r runRecord, mayWrite bool) (effect, string) {
	out, state := ex.inner.Apply(r, mayWrite)
	return fromExecOutcome(out), state
}
func (ex *fileExecution) cleanup(r runRecord, state string) { ex.inner.Cleanup(r, state) }
