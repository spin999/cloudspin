package analyzer

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"getspin/internal/domain"
)

// defaultNodeMajor is used when a project does not say which Node.js version it needs.
const defaultNodeMajor = 24

var lockFiles = []struct {
	name    string
	manager domain.PackageManager
}{
	{"pnpm-lock.yaml", domain.PNPM}, {"package-lock.json", domain.NPM}, {"npm-shrinkwrap.json", domain.NPM},
	{"yarn.lock", domain.Yarn}, {"bun.lock", domain.Bun}, {"bun.lockb", domain.Bun},
}

var (
	declaredManager = regexp.MustCompile(`^(npm|pnpm|yarn|bun)@`)
	exactVersion    = regexp.MustCompile(`^v?(\d+(?:\.\d+){0,2})$`)
	majorRange      = regexp.MustCompile(`^[v^~=]?\s*(\d+)(?:\.(?:\d+|x|\*)){0,2}$`)
	minimumRange    = regexp.MustCompile(`^>=\s*v?(\d+)(?:\.\d+){0,2}$`)
)

type lockFile struct {
	path    string
	manager domain.PackageManager
}

func (a *analysis) detectToolchain() {
	if a.pkg == nil {
		return
	}
	locks := a.findLockFiles()
	conflicting := false
	for _, lock := range locks {
		conflicting = conflicting || lock.manager != locks[0].manager
	}
	manager := a.declaredPackageManager()
	if manager == "" && len(locks) > 0 && !conflicting {
		manager = locks[0].manager
	}
	a.spec.PackageManager = manager

	if manager == "" && conflicting {
		a.ask(domain.FieldInstall, "Several lock files were found. Which package manager should the build use?")
		return
	}
	if a.buildScript() != "" {
		a.spec.Build.Command = buildCommand(manager)
	}
	for _, lock := range locks {
		if lock.manager == manager {
			text, _ := a.repo.read(lock.path)
			a.spec.LockFile, a.spec.Build.Install = lock.path, installCommand(manager, text)
			return
		}
	}
	if len(a.pkg.object("dependencies"))+len(a.pkg.object("devDependencies")) > 0 {
		a.ask(domain.FieldInstall, "No matching lock file was found. Can you create and commit one, so that builds are repeatable?")
	}
}

// findLockFiles returns the lock files in the closest directory that has any.
func (a *analysis) findLockFiles() []lockFile {
	for _, dir := range a.repo.directoriesUp() {
		var found []lockFile
		for _, lock := range lockFiles {
			if name := path.Join(dir, lock.name); a.repo.exists(name) {
				found = append(found, lockFile{name, lock.manager})
			}
		}
		if len(found) > 0 {
			if dir != a.repo.project {
				a.assume(domain.FieldInstall, "The lock file is in a parent directory, so dependencies are installed as part of that workspace.")
			}
			return found
		}
	}
	return nil
}

// declaredPackageManager reads the packageManager field of the closest package.json that has one.
func (a *analysis) declaredPackageManager() domain.PackageManager {
	for _, dir := range a.repo.directoriesUp() {
		pkg := a.pkg
		if dir != a.repo.project {
			text, _ := a.repo.read(path.Join(dir, "package.json"))
			pkg, _ = parseObject(text, "package.json") // An unreadable parent declares nothing.
		}
		if match := declaredManager.FindStringSubmatch(pkg.text("packageManager")); match != nil {
			return domain.PackageManager(match[1])
		}
	}
	return ""
}

func buildCommand(manager domain.PackageManager) string {
	switch manager {
	case domain.PNPM:
		return "pnpm build"
	case domain.Yarn:
		return "yarn build"
	case domain.Bun:
		return "bun run build"
	default:
		return "npm run build"
	}
}

// installCommand returns the command that fails rather than change the lock file.
func installCommand(manager domain.PackageManager, lockText string) string {
	switch manager {
	case domain.PNPM:
		return "pnpm install --frozen-lockfile"
	case domain.Bun:
		return "bun install --frozen-lockfile"
	case domain.Yarn:
		if strings.Contains(lockText, "yarn lockfile v1") {
			return "yarn install --frozen-lockfile"
		}
		return "yarn install --immutable"
	default:
		return "npm ci"
	}
}

func (a *analysis) detectRuntime() {
	if version := a.pinnedNodeVersion(); version != "" {
		a.spec.Runtime = "node@" + version
		return
	}
	allowed := strings.TrimSpace(a.pkg.object("engines").text("node"))
	if match := majorRange.FindStringSubmatch(allowed); match != nil {
		a.spec.Runtime = "node@" + match[1]
		return
	}
	chosen := defaultNodeMajor
	minimum := minimumRange.FindStringSubmatch(allowed)
	if minimum != nil {
		if major, err := strconv.Atoi(minimum[1]); err == nil {
			chosen = max(chosen, major)
		}
	}
	if allowed != "" && minimum == nil {
		a.ask(domain.FieldRuntime, "Which Node.js version should the build use? package.json allows %s.", allowed)
	} else {
		a.assume(domain.FieldRuntime, "No exact Node.js version is set, so the build uses Node.js %d.", chosen)
	}
	a.spec.Runtime = "node@" + strconv.Itoa(chosen)
}

func (a *analysis) pinnedNodeVersion() string {
	for _, dir := range a.repo.directoriesUp() {
		for _, name := range []string{".nvmrc", ".node-version"} {
			text, _ := a.repo.read(path.Join(dir, name))
			if match := exactVersion.FindStringSubmatch(strings.TrimSpace(text)); match != nil {
				return match[1]
			}
		}
	}
	if match := exactVersion.FindStringSubmatch(a.pkg.object("volta").text("node")); match != nil {
		return match[1]
	}
	return ""
}
