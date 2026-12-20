package rsync

import (
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"testing"

	gokrsync "github.com/gokrazy/rsync"
)

// localRemote implements remoteClient by running commands and the rsync receiver
// on the LOCAL machine with the real rsync binary, into real temp directories.
// This exercises the whole Sync path (gokr-rsync client-sender -> real rsync
// receiver, then the real-rsync promote) exactly as in production, minus SSH.
type localRemote struct {
	commands []string
}

func (r *localRemote) RunCommand(cmd string) (string, error) {
	r.commands = append(r.commands, cmd)
	out, err := exec.Command("sh", "-c", cmd).CombinedOutput()
	return string(out), err
}

func (r *localRemote) MkdirAll(path string) error { return os.MkdirAll(path, 0o755) }

func (r *localRemote) RsyncSender(remoteCmd string, run func(io.ReadWriteCloser) error) error {
	cmd := exec.Command("sh", "-c", remoteCmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	runErr := run(&gokrsync.BothCloser{ReadCloser: io.NopCloser(stdout), WriteCloser: stdin})
	if waitErr := cmd.Wait(); waitErr != nil && runErr == nil {
		return waitErr
	}
	return runErr
}

// releaseSet lists files and symlinks (not directories) under root, as relative
// slash paths.
func releaseSet(t *testing.T, root string) []string {
	t.Helper()
	var got []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		got = append(got, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("walk release: %v", err)
	}
	sort.Strings(got)
	return got
}

func scanFixture(t *testing.T, src string) ([]FileInfo, []string) {
	t.Helper()
	scanner, err := NewScanner(SyncOptions{
		SourceDir:       src,
		IncludePatterns: []string{"**"},
		ExcludePatterns: []string{"node_modules/"},
	})
	if err != nil {
		t.Fatalf("NewScanner: %v", err)
	}
	files, err := scanner.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	var rel []string
	for _, f := range files {
		rel = append(rel, f.RelPath)
	}
	sort.Strings(rel)
	return files, rel
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeFileMode writes content then chmods to an explicit mode. os.WriteFile's
// perm argument is masked by the process umask, so the source's intended mode
// must be set with an explicit Chmod for permission-preservation tests.
func writeFileMode(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	writeFile(t, path, content)
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// TestSyncTransfersScannedSet is the oracle test: whatever the go-git scanner
// includes must land in the release directory exactly, and nothing else.
func TestSyncTransfersScannedSet(t *testing.T) {
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("rsync not installed")
	}

	src := t.TempDir()
	deploy := t.TempDir()
	release := filepath.Join(deploy, "releases", "20240105120000")

	writeFile(t, filepath.Join(src, "app/config.php"), "config")
	writeFile(t, filepath.Join(src, "dir/b bin"), "bb") // spaced name
	writeFile(t, filepath.Join(src, "index.php"), "index")
	// A file larger than one rsync token chunk (>32 KiB), so the multi-chunk
	// literal-send path in sendFile is exercised.
	writeFile(t, filepath.Join(src, "big.bin"), strings.Repeat("x", 200*1024))
	writeFile(t, filepath.Join(src, "node_modules/huge.js"), "junk") // excluded
	if err := os.Symlink("../index.php", filepath.Join(src, "app/link.php")); err != nil {
		t.Fatal(err)
	}

	files, want := scanFixture(t, src)
	// Sanity: the excluded dir is not in the scanned set.
	for _, p := range want {
		if p == "node_modules/huge.js" {
			t.Fatalf("scanner included an excluded file: %v", want)
		}
	}

	// Empty modes: fall back to --perms so this set-oracle test runs on any rsync
	// (including openrsync, which lacks --chmod). Mode normalization is covered by
	// TestSyncNormalizesModes.
	s := NewSyncer(&localRemote{}, release, false, deploy, src, "", "")
	if err := s.Sync(files); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	got := releaseSet(t, release)
	if !equalStrings(got, want) {
		t.Errorf("release set != scanned set\n got: %v\nwant: %v", got, want)
	}

	// The symlink must be a symlink in the release, not a dereferenced copy.
	if fi, err := os.Lstat(filepath.Join(release, "app/link.php")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("app/link.php not a symlink in release: mode=%v err=%v", fi.Mode(), err)
	}
}

// TestSyncPrunesRemovedFiles verifies the promote's --files-from + --delete
// removes a file that is no longer in the scanned set on a subsequent deploy.
func TestSyncPrunesRemovedFiles(t *testing.T) {
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("rsync not installed")
	}

	src := t.TempDir()
	deploy := t.TempDir()
	release := filepath.Join(deploy, "current")

	writeFile(t, filepath.Join(src, "keep.php"), "keep")
	writeFile(t, filepath.Join(src, "dir/gone.php"), "gone")

	files, _ := scanFixture(t, src)
	s := NewSyncer(&localRemote{}, release, false, deploy, src, "", "")
	if err := s.Sync(files); err != nil {
		t.Fatalf("first Sync: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(release, "dir/gone.php")); err != nil {
		t.Fatalf("dir/gone.php should exist after first sync: %v", err)
	}

	// Remove the file from the source and re-deploy.
	if err := os.Remove(filepath.Join(src, "dir/gone.php")); err != nil {
		t.Fatal(err)
	}
	files, _ = scanFixture(t, src)
	if err := s.Sync(files); err != nil {
		t.Fatalf("second Sync: %v", err)
	}

	if _, err := os.Lstat(filepath.Join(release, "dir/gone.php")); !os.IsNotExist(err) {
		t.Errorf("dir/gone.php was not pruned from release (err=%v)", err)
	}
	if _, err := os.Lstat(filepath.Join(release, "keep.php")); err != nil {
		t.Errorf("keep.php should still exist: %v", err)
	}
}

// rsyncSupportsChmod reports whether the local rsync understands --chmod. GNU
// rsync does; macOS's openrsync does not, so mode-normalization tests skip there
// (they are validated in CI on Linux/GNU rsync).
func rsyncSupportsChmod(t *testing.T) bool {
	t.Helper()
	if _, err := exec.LookPath("rsync"); err != nil {
		return false
	}
	empty := t.TempDir()
	dst := t.TempDir()
	// A no-op transfer of an empty dir: succeeds on GNU rsync, errors ("invalid
	// argument"/"unknown option") on openrsync.
	err := exec.Command("rsync", "-rlt", "--perms", "--chmod=D2775,F664,F+X",
		empty+"/", dst+"/").Run()
	return err == nil
}

// TestSyncNormalizesModes verifies the promote leg normalizes deployed file and
// directory modes to the configured file_mode/dir_mode (instead of copying loose
// source modes), while keeping the exec bit for files that carry it in the source.
func TestSyncNormalizesModes(t *testing.T) {
	if !rsyncSupportsChmod(t) {
		t.Skip("rsync does not support --chmod (e.g. macOS openrsync); validated in CI on GNU rsync")
	}

	src := t.TempDir()
	deploy := t.TempDir()
	release := filepath.Join(deploy, "releases", "20240105120000")

	// Loose source modes, mirroring the real-world report (#41).
	writeFileMode(t, filepath.Join(src, "bin/run.sh"), "#!/bin/sh\n", 0o777)
	writeFileMode(t, filepath.Join(src, "config.php"), "config", 0o666)
	writeFileMode(t, filepath.Join(src, "secret.env"), "secret", 0o600)
	if err := os.Chmod(filepath.Join(src, "bin"), 0o777); err != nil {
		t.Fatal(err)
	}

	assertMode := func(rel string, want os.FileMode) {
		t.Helper()
		fi, err := os.Stat(filepath.Join(release, rel))
		if err != nil {
			t.Fatalf("stat %s: %v", rel, err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("%s mode = %o, want %o", rel, got, want)
		}
	}

	s := NewSyncer(&localRemote{}, release, false, deploy, src, "0664", "2775")

	// First sync into a fresh release.
	files, _ := scanFixture(t, src)
	if err := s.Sync(files); err != nil {
		t.Fatalf("first Sync: %v", err)
	}
	// Executable source file keeps the exec bit (F+X) at the normalized 0775.
	assertMode("bin/run.sh", 0o775)
	// Non-executable files are normalized to the group-writable file_mode,
	// regardless of their loose source mode.
	assertMode("config.php", 0o664)
	assertMode("secret.env", 0o664)
	// Directories are normalized to dir_mode's base (0775). With --perms + --chmod
	// the setgid bit is applied directly (no setgid parent needed here); the group
	// it inherits is environment-dependent and covered by TestSyncInheritsSetgid.
	assertMode("bin", 0o775)
	if fi, err := os.Stat(filepath.Join(release, "bin")); err != nil {
		t.Fatalf("stat bin: %v", err)
	} else if fi.Mode()&os.ModeSetgid == 0 {
		t.Errorf("bin missing setgid bit; mode=%v", fi.Mode())
	}

	// Re-sync with the cache already populated: normalized modes must still hold,
	// not the loose source modes.
	files, _ = scanFixture(t, src)
	if err := s.Sync(files); err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	assertMode("config.php", 0o664)
	assertMode("bin/run.sh", 0o775)
}

// TestSyncNormalizesCacheModes verifies the PUSH leg normalizes the persistent
// cache directory and its contents (not just the promoted release), proving the
// --chmod injection into the real-rsync server command works.
func TestSyncNormalizesCacheModes(t *testing.T) {
	if !rsyncSupportsChmod(t) {
		t.Skip("rsync does not support --chmod (e.g. macOS openrsync); validated in CI on GNU rsync")
	}

	src := t.TempDir()
	deploy := t.TempDir()
	release := filepath.Join(deploy, "releases", "20240105120000")
	cache := filepath.Join(deploy, ".shippy", "cache")

	writeFileMode(t, filepath.Join(src, "vendor/pkg/.gitignore"), "x", 0o666)
	if err := os.Chmod(filepath.Join(src, "vendor"), 0o777); err != nil {
		t.Fatal(err)
	}

	s := NewSyncer(&localRemote{}, release, false, deploy, src, "0664", "2775")
	files, _ := scanFixture(t, src)
	if err := s.Sync(files); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	// Cache dirs: group-writable base (0775) + setgid, not world-writable.
	for _, rel := range []string{"vendor", "vendor/pkg"} {
		fi, err := os.Stat(filepath.Join(cache, rel))
		if err != nil {
			t.Fatalf("stat cache/%s: %v", rel, err)
		}
		if got := fi.Mode().Perm(); got != 0o775 {
			t.Errorf("cache/%s mode = %o, want 0775", rel, got)
		}
		if fi.Mode()&os.ModeSetgid == 0 {
			t.Errorf("cache/%s missing setgid bit; mode=%v", rel, fi.Mode())
		}
	}
	// Cache file is group-writable (0664), not the loose 0666 source mode.
	fi, err := os.Stat(filepath.Join(cache, "vendor/pkg/.gitignore"))
	if err != nil {
		t.Fatalf("stat cache file: %v", err)
	}
	if got := fi.Mode().Perm(); got != 0o664 {
		t.Errorf("cache file mode = %o, want 0664", got)
	}
}

// TestSyncCreatesReleaseDirsBeforePromote verifies the promote creates the
// release directories with mkdir under dir_mode's umask before rsync runs. rsync
// would otherwise create them with temporary modes and chmod them afterwards,
// and a chmod by a deploy user outside the inherited group (e.g. www-data) makes
// the kernel drop the setgid bit, so deeper levels get the wrong group.
func TestSyncCreatesReleaseDirsBeforePromote(t *testing.T) {
	if !rsyncSupportsChmod(t) {
		t.Skip("rsync does not support --chmod (e.g. macOS openrsync); validated in CI on GNU rsync")
	}

	src := t.TempDir()
	deploy := t.TempDir()
	release := filepath.Join(deploy, "releases", "20240105120000")
	writeFileMode(t, filepath.Join(src, "a/b c/app.php"), "x", 0o644)

	remote := &localRemote{}
	s := NewSyncer(remote, release, false, deploy, src, "0664", "2775")
	files, _ := scanFixture(t, src)
	if err := s.Sync(files); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	var promote string
	for _, c := range remote.commands {
		if strings.Contains(c, "rsync -rlt") {
			promote = c
		}
	}
	mkdirs := strings.Index(promote, "xargs -0 mkdir -p")
	if !strings.HasPrefix(promote, "umask 0002 && ") || mkdirs < 0 || mkdirs > strings.Index(promote, "rsync -rlt") {
		t.Fatalf("promote does not create the dirs under umask 0002 before rsync: %q", promote)
	}

	if _, err := os.Stat(filepath.Join(release, "a/b c/app.php")); err != nil {
		t.Errorf("file not promoted into a dir with a space: %v", err)
	}
}

// gidOf returns the group id of a path (Linux/Unix test helper).
func gidOf(t *testing.T, path string) uint32 {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("no syscall.Stat_t for %s", path)
	}
	return st.Gid
}

// TestSyncInheritsSetgidFromParent verifies that when the deploy tree carries the
// setgid bit (mirroring a setgid $siteroot), the release directories inherit the
// group and the setgid flag, and files are group-writable — the #44 requirement.
// Setgid directory inheritance is a Linux filesystem behavior, so this is gated on
// Linux (and on rsync --chmod support).
func TestSyncInheritsSetgidFromParent(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("setgid directory inheritance is a Linux filesystem behavior")
	}
	if !rsyncSupportsChmod(t) {
		t.Skip("rsync does not support --chmod")
	}

	src := t.TempDir()
	deploy := t.TempDir()
	// Make the deploy base setgid, mirroring a setgid $siteroot. MkdirAll masks the
	// setgid bit, so set it explicitly with Chmod.
	if err := os.Chmod(deploy, 0o2775); err != nil {
		t.Fatal(err)
	}
	release := filepath.Join(deploy, "releases", "20240105120000")

	writeFileMode(t, filepath.Join(src, "sub/app.php"), "x", 0o600)

	s := NewSyncer(&localRemote{}, release, false, deploy, src, "0664", "2775")
	files, _ := scanFixture(t, src)
	if err := s.Sync(files); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	wantGid := gidOf(t, deploy)
	for _, rel := range []string{".", "sub"} {
		fi, err := os.Stat(filepath.Join(release, rel))
		if err != nil {
			t.Fatalf("stat %q: %v", rel, err)
		}
		if fi.Mode()&os.ModeSetgid == 0 {
			t.Errorf("dir %q missing setgid; mode=%v", rel, fi.Mode())
		}
		if g := gidOf(t, filepath.Join(release, rel)); g != wantGid {
			t.Errorf("dir %q gid=%d, want inherited %d", rel, g, wantGid)
		}
	}
	// A file under the inherited tree must be group-writable (0664).
	fi, err := os.Stat(filepath.Join(release, "sub/app.php"))
	if err != nil {
		t.Fatalf("stat file: %v", err)
	}
	if got := fi.Mode().Perm(); got != 0o664 {
		t.Errorf("file mode = %o, want 0664", got)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
