package rsync

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ochorocho/shippy/internal/ssh"
	"github.com/ochorocho/shippy/internal/ui"
)

// legacyCacheDir is where shippy kept its cache before it moved into .shippy/.
// When deploy_path is the user's home, this is also the XDG cache of other tools.
const legacyCacheDir = ".cache"

// cacheDir returns the remote rsync cache directory. It is pushed to with
// --delete, so it must be a directory only shippy writes to.
func cacheDir(deployPath string) string {
	return filepath.Join(deployPath, ".shippy", "cache")
}

// migrateCacheScript moves .cache to .shippy/cache, once. It only does so when a
// release contains every path in .cache, which proves shippy put them there.
// Any doubt (foreign or unreadable entries, a symlink) leaves .cache alone.
const migrateCacheScript = `
cd "$0" || exit 1
[ -e .shippy/cache ] && exit 0
{ [ -d .cache ] && [ ! -L .cache ] && [ -n "$(ls -A .cache)" ]; } || exit 0
for release in releases/*/; do
  foreign=$(cd .cache && find . -exec sh -c '
    for path; do [ -e "$0$path" ] || [ -L "$0$path" ] || echo foreign; done
  ' "../$release" {} + 2>&1) || continue
  [ -z "$foreign" ] || continue
  mkdir -p .shippy && mv .cache .shippy/cache && echo moved
  exit
done
echo kept
`

// migrateLegacyCache keeps the first deploy after the move incremental. It never
// fails the deploy: without the old cache, all files are simply uploaded again.
func (s *Syncer) migrateLegacyCache(out *ui.Output) {
	legacy := filepath.Join(s.deployPath, legacyCacheDir)
	output, err := s.client.RunCommand(
		fmt.Sprintf("sh -c %s %s", ssh.Quote(migrateCacheScript), ssh.Quote(s.deployPath)),
	)
	if err != nil {
		out.Warning("Could not reuse the old cache %s, uploading all files: %v", legacy, err)
		return
	}
	switch strings.TrimSpace(output) {
	case "moved":
		out.Info("  Moved the cache from %s to %s", legacy, cacheDir(s.deployPath))
	case "kept":
		out.Info("  Left %s untouched, it may hold files of other tools. Shippy no longer uses it.", legacy)
	}
}
