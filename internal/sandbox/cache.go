package sandbox

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"getspin/internal/domain"
)

// cacheDir holds downloaded packages between builds.
const cacheDir = "/cache"

// CacheVolumeName returns the volume for a repository. Projects never share one, so that a
// bad dependency of one project cannot tamper with the packages of another.
func CacheVolumeName(repository string) string {
	return "getspin-cache-" + domain.HashBytes([]byte(filepath.Clean(repository)))[:24]
}

// cacheSettings points each package manager to the cache.
func cacheSettings(command string) []string {
	settings := []string{
		"npm_config_cache=" + cacheDir + "/npm",
		"YARN_CACHE_FOLDER=" + cacheDir + "/yarn",        // Yarn 1
		"YARN_GLOBAL_FOLDER=" + cacheDir + "/yarn-berry", // Yarn 2 and later
		"BUN_INSTALL_CACHE_DIR=" + cacheDir + "/bun",
	}
	if strings.Contains(command, "pnpm") { // npm warns about settings it does not know.
		settings = append(settings, "npm_config_store_dir="+cacheDir+"/pnpm", "pnpm_config_store_dir="+cacheDir+"/pnpm")
	}
	return settings
}

// ensureCache creates the volume when needed.
func (s *Sandbox) ensureCache(ctx context.Context, volume string) error {
	if _, err := s.docker.output(ctx, "volume", "create", "--label", "getspin.cache=true", volume); err != nil {
		return sandboxError(ctx, "The package cache could not be created.", err)
	}
	return nil
}

// cacheUsage returns the size of the cache in bytes.
func (c *container) cacheUsage(ctx context.Context) (int64, error) {
	out, err := c.docker.output(ctx, "exec", c.name, "du", "-sk", cacheDir)
	if err != nil {
		return 0, err
	}
	kilobytes, _, _ := strings.Cut(out, "\t")
	size, err := strconv.ParseInt(kilobytes, 10, 64)
	return size << 10, err
}
