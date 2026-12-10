//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

func openActionDirectory(name string) (int, string, error) {
	root, err := unix.Open(os.Getenv("CONTINUUM_FILES_PATH"), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return -1, "", err
	}
	defer unix.Close(root)
	fd, err := unix.Openat2(root, name, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if errors.Is(err, unix.EXDEV) && name != "." && name != "" {
		// Allow Docker per-folder bind mounts directly under CONTINUUM_FILES_PATH while still blocking nested mounts inside them.
		top, rest, hasRest := strings.Cut(name, "/")
		mountFD, mountErr := unix.Openat2(root, top, &unix.OpenHow{
			Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
			Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS,
		})
		if mountErr == nil {
			if !hasRest || rest == "" {
				fd, err = mountFD, nil
			} else {
				fd, err = unix.Openat2(mountFD, rest, &unix.OpenHow{
					Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
					Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
				})
				unix.Close(mountFD)
			}
		}
	}
	if err != nil {
		return -1, "", err
	}
	var stat unix.Stat_t
	if err = unix.Fstat(fd, &stat); err != nil {
		unix.Close(fd)
		return -1, "", err
	}
	return fd, fileIdentity(stat), nil
}

func fileDirectoryIdentity(name string) (string, error) {
	fd, id, err := openActionDirectory(name)
	if err == nil {
		unix.Close(fd)
	}
	return id, err
}

func fileIdentity(stat unix.Stat_t) string { return fmt.Sprintf("%x:%x", stat.Dev, stat.Ino) }

func actionEntry(parent int, name string) (unix.Stat_t, error) {
	var stat unix.Stat_t
	err := unix.Fstatat(parent, name, &stat, unix.AT_SYMLINK_NOFOLLOW)
	return stat, err
}

func readActionFile(parent int, name string) (fileSnapshot, error) {
	fd, err := unix.Openat2(parent, name, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if errors.Is(err, unix.ENOENT) {
		return fileSnapshot{}, nil
	}
	if err != nil {
		return fileSnapshot{}, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var before, after unix.Stat_t
	if err = unix.Fstat(fd, &before); err != nil || before.Mode&unix.S_IFMT != unix.S_IFREG || before.Nlink != 1 || before.Size > fileActionLimit {
		return fileSnapshot{}, errors.New("target must be a regular text document with one hard link")
	}
	raw, err := io.ReadAll(io.LimitReader(f, fileActionLimit+1))
	if err != nil || len(raw) > fileActionLimit || !utf8.Valid(raw) || strings.ContainsRune(string(raw), 0) {
		return fileSnapshot{}, errors.New("target does not contain supported text")
	}
	if err = unix.Fstat(fd, &after); err != nil || before.Ctim != after.Ctim || before.Mtim != after.Mtim || before.Size != int64(len(raw)) {
		return fileSnapshot{}, errors.New("target changed while it was being read")
	}
	id := fileIdentity(after)
	version := digest([]byte(fmt.Sprintf("%s:%x:%v:%s", id, after.Mode, after.Mtim, digest(raw))))
	return fileSnapshot{body: string(raw), version: version, identity: id, mode: after.Mode}, nil
}

func inspectActionFile(name string) (fileSnapshot, error) {
	fd, _, err := openActionDirectory(path.Dir(name))
	if err != nil {
		return fileSnapshot{}, err
	}
	defer unix.Close(fd)
	return readActionFile(fd, path.Base(name))
}

type fileExecution struct {
	from, to            int
	target, dest, stage string
}

func openFileExecution(r runRecord) (*fileExecution, error) {
	f := r.Payload.File
	from, id, err := openActionDirectory(path.Dir(f.Path))
	if err != nil {
		return nil, err
	}
	ex := &fileExecution{from: from, to: from, target: path.Base(f.Path), stage: ".continuum-" + r.ID + ".pending"}
	if id != f.Parent {
		ex.close()
		return nil, errors.New("target directory changed after review")
	}
	if f.Destination != "" {
		ex.dest = path.Base(f.Destination)
		to, destID, err := openActionDirectory(path.Dir(f.Destination))
		if err != nil || destID != f.DestinationParent {
			if err == nil {
				unix.Close(to)
			}
			ex.close()
			return nil, errors.New("destination directory changed after review")
		}
		ex.to = to
	}
	return ex, nil
}

func (ex *fileExecution) close() {
	if ex.from != ex.to {
		unix.Close(ex.to)
	}
	unix.Close(ex.from)
}

func (ex *fileExecution) stageFile(r runRecord) (string, error) {
	p := r.Payload.File
	current, err := readActionFile(ex.from, ex.target)
	if err != nil || current.version != p.Expected {
		return "", errors.New("File changed after review. Prepare a new proposal.")
	}
	switch r.Tool {
	case "file.move", "file.rename":
		return current.identity, nil
	case "file.mkdir":
		if err := unix.Mkdirat(ex.from, ex.stage, 0700); err != nil {
			return "", err
		}
	default:
		mode := uint32(0600)
		if p.Expected != "" {
			mode = current.mode & 0777
		}
		fd, err := unix.Openat(ex.from, ex.stage, unix.O_WRONLY|unix.O_CLOEXEC|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW, mode)
		if err != nil {
			return "", err
		}
		f := os.NewFile(uintptr(fd), ex.stage)
		_, err = io.WriteString(f, r.Payload.Body)
		if err == nil {
			err = f.Chmod(os.FileMode(mode))
		}
		if err == nil {
			err = f.Sync()
		}
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			_ = unix.Unlinkat(ex.from, ex.stage, 0)
			return "", errors.Join(err, closeErr)
		}
	}
	stat, err := actionEntry(ex.from, ex.stage)
	if err != nil {
		return "", err
	}
	ref := fileIdentity(stat)
	if p.Expected != "" {
		ref += "/" + current.identity
	}
	return ref, unix.Fsync(ex.from)
}

func (ex *fileExecution) apply(r runRecord, mayWrite bool) (effect, string) {
	p := r.Payload.File
	resultID, originalID, _ := strings.Cut(r.Ref, "/")
	isMove := r.Tool == "file.move" || r.Tool == "file.rename"
	isDirectory := r.Tool == "file.mkdir"
	targetFD, target := ex.from, ex.target
	if isMove {
		targetFD, target = ex.to, ex.dest
	}
	done := func() (effect, string) {
		receipt := map[string]any{"path": p.DisplayPath, "verification": "Read back the approved filesystem result", "synchronized": false}
		if isMove {
			receipt["destination"] = p.DisplayDestination
		}
		if !isDirectory {
			current, err := readActionFile(targetFD, target)
			if err != nil || current.identity != resultID || isMove && current.version != p.Expected || !isMove && current.body != r.Payload.Body {
				return fileError("uncertain", "The resulting document changed before verification")
			}
			receipt["version"], receipt["contentHash"] = current.version, digest([]byte(current.body))
		} else {
			receipt["indexState"] = "no searchable content"
			current, err := actionEntry(targetFD, target)
			if err != nil || current.Mode&unix.S_IFMT != unix.S_IFDIR || fileIdentity(current) != resultID {
				return fileError("uncertain", "The resulting directory could not be verified")
			}
		}
		if err := unix.Fsync(ex.from); err != nil {
			return fileError("uncertain", "Could not confirm filesystem durability")
		}
		if ex.to != ex.from {
			if err := unix.Fsync(ex.to); err != nil {
				return fileError("uncertain", "Could not confirm destination durability")
			}
		}
		return effect{ref: r.Ref, result: receipt}, "verified"
	}
	confirmReplace := func() (effect, string) {
		displaced, readErr := readActionFile(ex.from, ex.stage)
		if readErr == nil && displaced.version == p.Expected {
			return done()
		}
		// Roll back the existing exchange by identity, even if the host edit exceeds the text-edit limit.
		replacement, err := readActionFile(ex.from, ex.target)
		if err == nil && replacement.identity == resultID && replacement.body == r.Payload.Body {
			if staged, err := actionEntry(ex.from, ex.stage); err == nil && staged.Mode&unix.S_IFMT == unix.S_IFREG && staged.Nlink == 1 && fileIdentity(staged) == originalID &&
				unix.Renameat2(ex.from, ex.stage, ex.from, ex.target, unix.RENAME_EXCHANGE) == nil {
				restored, err := actionEntry(ex.from, ex.target)
				if err != nil || fileIdentity(restored) != fileIdentity(staged) || restored.Mode&unix.S_IFMT != unix.S_IFREG || unix.Fsync(ex.from) != nil {
					return fileError("uncertain", "Could not confirm the displaced file was safely restored")
				}
				return fileError("failed", "The file changed during replacement. Its changed version was put back.")
			}
		}
		return fileError("uncertain", "The file changed during replacement. Inspect the target and retained staging file.")
	}
	stat, statErr := actionEntry(targetFD, target)
	if statErr == nil && fileIdentity(stat) == resultID {
		if isDirectory {
			if stat.Mode&unix.S_IFMT != unix.S_IFDIR {
				return fileError("uncertain", "The resulting directory identity changed")
			}
			return done()
		}
		if isMove {
			if _, err := actionEntry(ex.from, ex.target); !errors.Is(err, unix.ENOENT) {
				return fileError("uncertain", "Both source and destination exist after the move")
			}
			return done()
		}
		if p.Expected == "" {
			return done()
		}
		return confirmReplace()
	}
	if !mayWrite {
		return fileError("cancelled", "Workflow was cancelled before the file operation")
	}

	current, err := readActionFile(ex.from, ex.target)
	if err != nil || current.version != p.Expected {
		return fileError("failed", "File changed after review. Prepare a new proposal.")
	}
	if isMove {
		if current.identity != resultID {
			return fileError("failed", "Source changed after review")
		}
		err = unix.Renameat2(ex.from, ex.target, ex.to, ex.dest, unix.RENAME_NOREPLACE)
		if err == nil {
			moved, checkErr := readActionFile(ex.to, ex.dest)
			if checkErr != nil || moved.version != p.Expected {
				if unix.Renameat2(ex.to, ex.dest, ex.from, ex.target, unix.RENAME_NOREPLACE) == nil {
					return fileError("failed", "Source changed during the move. It was put back.")
				}
				return fileError("uncertain", "Source changed during the move. Inspect both locations.")
			}
			return done()
		}
	} else {
		staged, checkErr := actionEntry(ex.from, ex.stage)
		if checkErr != nil || fileIdentity(staged) != resultID {
			return fileError("uncertain", "The staged filesystem operation could not be identified")
		}
		if !isDirectory {
			data, checkErr := readActionFile(ex.from, ex.stage)
			if checkErr != nil || data.identity != resultID || data.body != r.Payload.Body {
				return fileError("failed", "Staged document changed before application")
			}
		}
		flag := uint(unix.RENAME_NOREPLACE)
		if p.Expected != "" {
			if originalID == "" {
				return fileError("failed", "Prepare a fresh file proposal before resuming this older replacement")
			}
			flag = unix.RENAME_EXCHANGE
		}
		err = unix.Renameat2(ex.from, ex.stage, ex.from, ex.target, flag)
		if err == nil {
			if p.Expected != "" {
				return confirmReplace()
			}
			return done()
		}
	}
	if errors.Is(err, unix.EXDEV) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EINVAL) {
		return fileError("failed", "This filesystem boundary does not support the required atomic operation")
	}
	if errors.Is(err, unix.EEXIST) {
		return fileError("failed", "The destination now exists. It was left intact.")
	}
	return fileError("failed", "The filesystem refused the operation")
}

func (ex *fileExecution) cleanup(r runRecord, state string) {
	if state == "uncertain" || r.Tool == "file.rename" || r.Tool == "file.move" {
		return
	}
	resultID, _, _ := strings.Cut(r.Ref, "/")
	if r.Tool == "file.mkdir" {
		if staged, err := actionEntry(ex.from, ex.stage); err == nil && fileIdentity(staged) == resultID {
			_ = unix.Unlinkat(ex.from, ex.stage, unix.AT_REMOVEDIR)
		}
		return
	}
	if staged, err := readActionFile(ex.from, ex.stage); err == nil &&
		(staged.identity == resultID && staged.body == r.Payload.Body || state == "verified" && staged.version != "" && staged.version == r.Payload.File.Expected) {
		_ = unix.Unlinkat(ex.from, ex.stage, 0)
	}
}
