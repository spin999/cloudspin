package source

import (
	"context"

	"getspin/internal/command"
	"getspin/internal/git"
)

// repository reads the developer's checkout. Except for fetching, it changes neither
// files, branches nor the index.
type repository struct{ git.Repo }

func open(stream command.Streamer, dir string) repository {
	return repository{git.Repo{Stream: stream, Dir: dir, Env: []string{
		"GIT_OPTIONAL_LOCKS=0", // Do not get in the way of the developer's own Git commands.
		// For the unreferenced commit that landed creates. It is never published.
		"GIT_AUTHOR_NAME=getspin", "GIT_AUTHOR_EMAIL=getspin@localhost", "GIT_COMMITTER_NAME=getspin", "GIT_COMMITTER_EMAIL=getspin@localhost",
	}}}
}

func (r repository) run(ctx context.Context, args ...string) (string, error) {
	return r.Run(ctx, args...)
}

func (r repository) ask(ctx context.Context, args ...string) (string, bool, error) {
	return r.Ask(ctx, args...)
}
