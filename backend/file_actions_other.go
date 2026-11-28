//go:build !linux

package main

import "errors"

var unsupportedFileActions = errors.New("File actions require the Linux worker with secure directory handles")

func fileDirectoryIdentity(string) (string, error)   { return "", unsupportedFileActions }
func inspectActionFile(string) (fileSnapshot, error) { return fileSnapshot{}, unsupportedFileActions }

type fileExecution struct{}

func openFileExecution(runRecord) (*fileExecution, error)  { return nil, unsupportedFileActions }
func (*fileExecution) close()                              {}
func (*fileExecution) stageFile(runRecord) (string, error) { return "", unsupportedFileActions }
func (*fileExecution) apply(runRecord, bool) (effect, string) {
	return fileError("failed", unsupportedFileActions.Error())
}
func (*fileExecution) cleanup(runRecord, string) {}
