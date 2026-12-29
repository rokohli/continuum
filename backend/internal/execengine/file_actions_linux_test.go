//go:build linux

package execengine

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// TestOpenActionDirectoryEXDEVBoundary verifies that openActionDirectory permits
// a single top-level per-folder mount under CONTINUUM_FILES_PATH (different st_dev)
// while rejecting nested mounts inside it, symlinks, and path traversal via openat2.
//
// Run inside a Linux environment with CAP_SYS_ADMIN (e.g. Docker --cap-add=SYS_ADMIN)
// and CONTINUUM_TEST_EXDEV=1.
func TestOpenActionDirectoryEXDEVBoundary(t *testing.T) {
	if os.Getenv("CONTINUUM_TEST_EXDEV") != "1" {
		t.Skip("set CONTINUUM_TEST_EXDEV=1 with Linux mount capability (CAP_SYS_ADMIN) to run bind-mount EXDEV test")
	}

	root := t.TempDir()
	topMount := filepath.Join(root, "top-mount")
	nestedMount := filepath.Join(topMount, "nested-mount")
	nestedSub := filepath.Join(topMount, "sub")
	nestedDeep := filepath.Join(nestedSub, "deep-mount")
	symTarget := t.TempDir()
	topSym := filepath.Join(root, "top-symlink")
	innerSym := filepath.Join(topMount, "inner-symlink")

	for _, dir := range []string{topMount, symTarget} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	if err := unix.Mount("tmpfs", topMount, "tmpfs", 0, "size=1m"); err != nil {
		t.Fatalf("mount top tmpfs: %v", err)
	}
	t.Cleanup(func() {
		_ = unix.Unmount(nestedDeep, unix.MNT_DETACH)
		_ = unix.Unmount(nestedMount, unix.MNT_DETACH)
		_ = unix.Unmount(topMount, unix.MNT_DETACH)
	})

	for _, dir := range []string{nestedMount, nestedSub, nestedDeep} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := unix.Mount("tmpfs", nestedMount, "tmpfs", 0, "size=1m"); err != nil {
		t.Fatalf("mount nested tmpfs: %v", err)
	}
	if err := unix.Mount("tmpfs", nestedDeep, "tmpfs", 0, "size=1m"); err != nil {
		t.Fatalf("mount deep nested tmpfs: %v", err)
	}

	if err := os.Symlink(symTarget, topSym); err != nil {
		t.Fatalf("symlink top: %v", err)
	}
	if err := os.Symlink(symTarget, innerSym); err != nil {
		t.Fatalf("symlink inner: %v", err)
	}

	if err := os.WriteFile(filepath.Join(topMount, "ok.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatalf("write ok.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nestedMount, "secret.txt"), []byte("nope"), 0o600); err != nil {
		t.Fatalf("write secret.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(symTarget, "escape.txt"), []byte("nope"), 0o600); err != nil {
		t.Fatalf("write escape.txt: %v", err)
	}

	// Single-file mount inside topMount to confirm readActionFile still rejects EXDEV files.
	boundFileSrc := filepath.Join(symTarget, "ro-bound.md")
	boundFileDst := filepath.Join(topMount, "ro-bound.md")
	if err := os.WriteFile(boundFileSrc, []byte("bound"), 0o600); err != nil {
		t.Fatalf("write boundFileSrc: %v", err)
	}
	if err := os.WriteFile(boundFileDst, nil, 0o600); err != nil {
		t.Fatalf("write boundFileDst: %v", err)
	}
	if err := unix.Mount(boundFileSrc, boundFileDst, "", unix.MS_BIND|unix.MS_RDONLY, ""); err != nil {
		t.Fatalf("bind mount file: %v", err)
	}
	t.Cleanup(func() {
		_ = unix.Unmount(boundFileDst, unix.MNT_DETACH)
	})

	t.Setenv("CONTINUUM_FILES_PATH", root)

	// Confirm the mounts genuinely cross devices.
	var rootStat, topStat, nestedStat unix.Stat_t
	if err := unix.Stat(root, &rootStat); err != nil {
		t.Fatalf("stat root: %v", err)
	}
	if err := unix.Stat(topMount, &topStat); err != nil {
		t.Fatalf("stat top: %v", err)
	}
	if err := unix.Stat(nestedMount, &nestedStat); err != nil {
		t.Fatalf("stat nested: %v", err)
	}
	if rootStat.Dev == topStat.Dev {
		t.Fatalf("expected distinct st_dev for root (%x) and topMount (%x)", rootStat.Dev, topStat.Dev)
	}
	if topStat.Dev == nestedStat.Dev {
		t.Fatalf("expected distinct st_dev for topMount (%x) and nestedMount (%x)", topStat.Dev, nestedStat.Dev)
	}

	t.Run("allows_top_level_mount", func(t *testing.T) {
		id, err := FileDirectoryIdentity("top-mount")
		if err != nil {
			t.Fatalf("expected top-level mount to be allowed, got: %v", err)
		}
		if id != fileIdentity(topStat) {
			t.Fatalf("identity mismatch: got %s want %s", id, fileIdentity(topStat))
		}
	})

	t.Run("allows_subdir_within_top_level_mount", func(t *testing.T) {
		if _, err := FileDirectoryIdentity("top-mount/sub"); err != nil {
			t.Fatalf("expected subdir inside top-level mount to be allowed, got: %v", err)
		}
	})

	t.Run("allows_regular_file_within_top_level_mount", func(t *testing.T) {
		snap, err := InspectActionFile("top-mount/ok.txt")
		if err != nil {
			t.Fatalf("expected regular file inside top-level mount to be readable, got: %v", err)
		}
		if snap.Body != "hello" {
			t.Fatalf("unexpected body: %q", snap.Body)
		}
	})

	t.Run("blocks_nested_mount_directly_under_top_mount", func(t *testing.T) {
		_, err := FileDirectoryIdentity("top-mount/nested-mount")
		if !errors.Is(err, unix.EXDEV) {
			t.Fatalf("expected EXDEV for nested mount, got: %v", err)
		}
		_, err = InspectActionFile("top-mount/nested-mount/secret.txt")
		if !errors.Is(err, unix.EXDEV) {
			t.Fatalf("expected EXDEV inspecting file in nested mount, got: %v", err)
		}
	})

	t.Run("blocks_deep_nested_mount", func(t *testing.T) {
		_, err := FileDirectoryIdentity("top-mount/sub/deep-mount")
		if !errors.Is(err, unix.EXDEV) {
			t.Fatalf("expected EXDEV for deep nested mount, got: %v", err)
		}
	})

	t.Run("blocks_top_and_nested_symlinks", func(t *testing.T) {
		if _, err := FileDirectoryIdentity("top-symlink"); err == nil {
			t.Fatal("expected top-level symlink to be blocked")
		}
		if _, err := FileDirectoryIdentity("top-mount/inner-symlink"); err == nil {
			t.Fatal("expected inner symlink to be blocked")
		}
	})

	t.Run("blocks_traversal_escape", func(t *testing.T) {
		for _, bad := range []string{"..", "../etc", "top-mount/..", "top-mount/../../etc"} {
			if _, err := FileDirectoryIdentity(bad); err == nil {
				t.Fatalf("expected traversal %q to be blocked", bad)
			}
		}
	})

	t.Run("blocks_single_file_bind_mount", func(t *testing.T) {
		// Wait: on Linux, a single-file bind mount from another fs triggers EXDEV on RESOLVE_NO_XDEV.
		_, err := InspectActionFile("top-mount/ro-bound.md")
		if !errors.Is(err, unix.EXDEV) {
			t.Fatalf("expected EXDEV for single-file bind mount, got: %v", err)
		}
	})
}
