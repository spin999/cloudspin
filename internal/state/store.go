package state

import (
	"path/filepath"

	"getspin/internal/domain"
	"getspin/internal/workspace"
)

type Key struct {
	AccountID   string
	Project     string
	Environment string
}

func KeyFor(cfg domain.Config) Key {
	return Key{AccountID: cfg.Target.AccountID, Project: cfg.Project.Name, Environment: domain.EnvironmentProduction}
}

func (k Key) Validate() error {
	var is domain.Issues
	is.Check(domain.ValidAccountID(k.AccountID), "accountId", "must be a 12-digit account ID")
	is.Check(domain.ValidProjectName(k.Project), "project", "must be a valid project name")
	is.Check(k.Environment == domain.EnvironmentProduction, "environment", "must be production")
	return is.Err(domain.CodeInvalidInput, "the project key")
}

type Store struct {
	root string
}

func NewStore(root string) (Store, error) {
	if !filepath.IsAbs(root) {
		return Store{}, domain.Errorf(domain.CodeInvalidInput, "the state folder %s is not an absolute path", root)
	}
	root = filepath.Clean(root)
	if repo, found := workspace.RepositoryRoot(root); found {
		return Store{}, &domain.Error{
			Code:     domain.CodeStateInvalid,
			Message:  "the state folder " + root + " is inside the Git repository " + repo,
			NextStep: "Keep getSpin state outside every repository.",
		}
	}
	return Store{root: root}, nil
}

func (s Store) dir(k Key) string {
	return filepath.Join(s.root, "projects", k.AccountID, k.Project, k.Environment)
}
