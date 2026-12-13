package fsutil

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.json")
	if err := WriteFileAtomic(p, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(p, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p)
	if err != nil || string(got) != "two" {
		t.Fatalf("got %q, %v", got, err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
			t.Errorf("perm = %v", fi.Mode().Perm())
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
}

func TestWriteFileAtomicMissingDir(t *testing.T) {
	err := WriteFileAtomic(filepath.Join(t.TempDir(), "missing", "a"), []byte("x"), 0o644)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}

func TestIsTempFile(t *testing.T) {
	for name, want := range map[string]bool{
		".a.json.tmp-123": true,
		"a.json":          false,
		".lock":           false,
		"a.tmp-1":         false,
	} {
		if IsTempFile(name) != want {
			t.Errorf("IsTempFile(%q) = %v", name, !want)
		}
	}
}

func TestRemoveIfExists(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x")
	if err := RemoveIfExists(p); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(p, nil, 0o644)
	if err := RemoveIfExists(p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("file not removed")
	}
}

// The lock must exclude other processes, so this test re-runs the test
// binary as a child that tries to take the same lock.
func TestLockDirExcludesOtherProcesses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("locking not implemented on Windows")
	}
	if dir := os.Getenv("FSUTIL_LOCK_CHILD"); dir != "" {
		_, err := LockDir(dir)
		if errors.Is(err, ErrLocked) {
			os.Exit(3)
		}
		os.Exit(0)
	}
	dir := t.TempDir()
	l, err := LockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	runChild := func() int {
		cmd := exec.Command(os.Args[0], "-test.run=TestLockDirExcludesOtherProcesses")
		cmd.Env = append(os.Environ(), "FSUTIL_LOCK_CHILD="+dir)
		err := cmd.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode()
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0
	}
	if code := runChild(); code != 3 {
		t.Fatalf("child took a held lock (exit %d)", code)
	}
	if err := l.Unlock(); err != nil {
		t.Fatal(err)
	}
	if code := runChild(); code != 0 {
		t.Fatalf("child could not take a released lock (exit %d)", code)
	}
}
