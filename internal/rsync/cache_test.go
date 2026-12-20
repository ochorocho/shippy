package rsync

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// legacyDeploy returns a deploy path (with a space and a quote) that an older
// shippy deployed app/a.php to, and the next release directory.
func legacyDeploy(t *testing.T) (deploy, release string) {
	t.Helper()
	deploy = filepath.Join(t.TempDir(), "it's a site")
	writeFile(t, filepath.Join(deploy, ".cache/app/a.php"), "a")
	writeFile(t, filepath.Join(deploy, "releases/20240101000000/app/a.php"), "a")
	release = filepath.Join(deploy, "releases", "20240102000000")
	if err := os.MkdirAll(release, 0o755); err != nil {
		t.Fatal(err)
	}
	return deploy, release
}

func syncFixture(t *testing.T, remote remoteClient, deploy, release string) {
	t.Helper()
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("rsync not installed")
	}
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "app/a.php"), "a")
	files, _ := scanFixture(t, src)
	if err := NewSyncer(remote, release, false, deploy, src, "", "").Sync(files); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if got := releaseSet(t, release); !equalStrings(got, []string{"app/a.php"}) {
		t.Errorf("release = %v, want only app/a.php", got)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestSyncMovesLegacyCache(t *testing.T) {
	deploy, release := legacyDeploy(t)
	before, err := os.Stat(filepath.Join(deploy, ".cache"))
	if err != nil {
		t.Fatal(err)
	}

	syncFixture(t, &localRemote{}, deploy, release)

	if exists(filepath.Join(deploy, ".cache")) {
		t.Error(".cache still exists")
	}
	after, err := os.Stat(cacheDir(deploy))
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Error("cache was recreated instead of moved")
	}
}

func TestSyncKeepsLegacyCacheItDoesNotOwn(t *testing.T) {
	tests := map[string]struct {
		prepare func(t *testing.T, deploy string)
		keep    string
	}{
		"foreign file next to shippy's files": {func(t *testing.T, deploy string) {
			writeFile(t, filepath.Join(deploy, ".cache/composer/files/x.zip"), "zip")
		}, ".cache/composer/files/x.zip"},
		"foreign empty file": {func(t *testing.T, deploy string) {
			writeFile(t, filepath.Join(deploy, ".cache/motd.legal-displayed"), "")
		}, ".cache/motd.legal-displayed"},
		"no earlier release": {func(t *testing.T, deploy string) {
			if err := os.RemoveAll(filepath.Join(deploy, "releases/20240101000000")); err != nil {
				t.Fatal(err)
			}
		}, ".cache/app/a.php"},
		"symlink": {func(t *testing.T, deploy string) {
			if err := os.Rename(filepath.Join(deploy, ".cache"), filepath.Join(deploy, "elsewhere")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("elsewhere", filepath.Join(deploy, ".cache")); err != nil {
				t.Fatal(err)
			}
		}, ".cache/app/a.php"},
		"new cache already in use": {func(t *testing.T, deploy string) {
			writeFile(t, filepath.Join(cacheDir(deploy), "app/a.php"), "a")
		}, ".cache/app/a.php"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			deploy, release := legacyDeploy(t)
			tt.prepare(t, deploy)

			syncFixture(t, &localRemote{}, deploy, release)

			if _, err := os.Stat(filepath.Join(deploy, tt.keep)); err != nil {
				t.Errorf("%s is gone: %v", tt.keep, err)
			}
			if !exists(filepath.Join(cacheDir(deploy), "app/a.php")) {
				t.Error("new cache was not filled")
			}
		})
	}
}

// failingMigration fails the migration command and runs everything else.
type failingMigration struct{ localRemote }

func (r *failingMigration) RunCommand(cmd string) (string, error) {
	if strings.HasPrefix(cmd, "sh -c ") {
		return "", errors.New("boom")
	}
	return r.localRemote.RunCommand(cmd)
}

func TestSyncSurvivesFailedCacheMigration(t *testing.T) {
	deploy, release := legacyDeploy(t)
	syncFixture(t, &failingMigration{}, deploy, release)
}
