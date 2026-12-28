//go:build !linux

package main

import "continuum/internal/execengine"

func fileDirectoryIdentity(string) (string, error)   { return execengine.FileDirectoryIdentity("") }
func inspectActionFile(string) (fileSnapshot, error) { return execengine.InspectActionFile("") }

type fileExecution struct{}

func openFileExecution(r runRecord) (*fileExecution, error) {
	_, err := execengine.OpenFileExecution(r)
	return nil, err
}
func (*fileExecution) close()                              {}
func (*fileExecution) stageFile(r runRecord) (string, error) { return (&execengine.FileExecution{}).StageFile(r) }
func (*fileExecution) apply(r runRecord, mayWrite bool) (effect, string) {
	out, state := (&execengine.FileExecution{}).Apply(r, mayWrite)
	return fromExecOutcome(out), state
}
func (*fileExecution) cleanup(runRecord, string) {}
