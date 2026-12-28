//go:build !linux

package execengine

import (
	"errors"

	"continuum/internal/core"
	"continuum/internal/tools"
)

var unsupportedFileActions = errors.New("File actions require the Linux worker with secure directory handles")

// FileDirectoryIdentity returns an error on non-Linux hosts lacking openat2 directory handle primitives.
func FileDirectoryIdentity(string) (string, error) { return "", unsupportedFileActions }

// InspectActionFile returns an error on non-Linux hosts lacking openat2 file handle primitives.
func InspectActionFile(string) (core.FileSnapshot, error) {
	return core.FileSnapshot{}, unsupportedFileActions
}

// FileExecution is a stub on non-Linux platforms.
type FileExecution struct{}

// OpenFileExecution returns unsupportedFileActions on non-Linux platforms.
func OpenFileExecution(tools.RunRecord) (*FileExecution, error) {
	return nil, unsupportedFileActions
}

// Close is a no-op stub on non-Linux platforms.
func (*FileExecution) Close() {}

// StageName returns an empty string on non-Linux platforms.
func (*FileExecution) StageName() string { return "" }

// StageFile returns unsupportedFileActions on non-Linux platforms.
func (*FileExecution) StageFile(tools.RunRecord) (string, error) {
	return "", unsupportedFileActions
}

// Apply returns a non-retryable failure on non-Linux platforms.
func (*FileExecution) Apply(tools.RunRecord, bool) (StepOutcome, string) {
	return FileError("failed", unsupportedFileActions.Error())
}

// Cleanup is a no-op stub on non-Linux platforms.
func (*FileExecution) Cleanup(tools.RunRecord, string) {}
