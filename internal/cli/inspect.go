package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"getspin/internal/doctor"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/terminal"
)

func (r *runner) doctorCommand() *cobra.Command {
	return r.newCommand("doctor", "Check that this machine is ready", cobra.NoArgs,
		func(ctx context.Context, s *session, _ []string) (result, error) {
			checks := doctor.Doctor{Runner: s.Runner, Platform: s.Platform}.Run(ctx, s.dir)
			if err := ctx.Err(); err != nil {
				return result{}, err
			}
			var failed []string
			for _, c := range checks {
				if c.Status == doctor.Failed {
					failed = append(failed, c.Name)
				}
			}
			text, data := renderChecks(checks), map[string]any{"checks": checks}
			if len(failed) > 0 {
				s.info(text)
				return result{}, &domain.Error{Code: domain.CodePrerequisiteMissing, Message: "Not ready: " + strings.Join(failed, ", ") + ".", Details: data}
			}
			return result{data: data, text: text}, nil
		})
}

type statusData struct {
	Live       *domain.Release `json:"live,omitzero"`
	Branch     string          `json:"branch"`
	Head       domain.Commit   `json:"head"`
	UpToDate   bool            `json:"upToDate"`
	RolledBack bool            `json:"rolledBack"`
}

func (r *runner) statusCommand() *cobra.Command {
	return r.newCommand("status", "Show what is live", cobra.NoArgs,
		func(ctx context.Context, s *session, _ []string) (result, error) {
			releases, err := s.engine.ListReleases(ctx, s.root)
			if err != nil {
				return result{}, err
			}
			source, err := s.engine.CheckSource(ctx, engine.SourceInput{ProjectRoot: s.root})
			if err != nil {
				return result{}, err
			}
			data := statusData{Branch: source.Report.DeploymentBranch, Head: source.Report.RemoteHead}
			if live := slices.IndexFunc(releases, func(r domain.Release) bool { return r.Live }); live >= 0 {
				data.Live = &releases[live]
				data.UpToDate = data.Live.CommitSHA == data.Head.SHA
			}
			data.RolledBack = slices.ContainsFunc(releases, func(r domain.Release) bool { return r.RolledBack && r.CommitSHA == data.Head.SHA })
			return result{data: data, text: renderStatus(data)}, nil
		})
}

func (r *runner) historyCommand() *cobra.Command {
	return r.newCommand("history", "List releases", cobra.NoArgs,
		func(ctx context.Context, s *session, _ []string) (result, error) {
			releases, err := s.engine.ListReleases(ctx, s.root)
			return result{data: releases, text: renderReleases(releases)}, err
		})
}

func (r *runner) logsCommand() *cobra.Command {
	in := engine.LogsInput{Limit: 200}
	cmd := r.newCommand("logs <deployment-id>", "Show build and deployment logs", cobra.ExactArgs(1),
		func(ctx context.Context, s *session, args []string) (result, error) {
			in.ProjectRoot = s.root
			in.DeploymentID = domain.DeploymentID(args[0])
			if err := in.Validate(); err != nil {
				return result{}, err
			}
			logs, err := s.engine.DeploymentLogs(ctx, in)
			return result{data: logs, text: renderLogs(in.DeploymentID, logs)}, err
		})
	cmd.Flags().IntVar(&in.Limit, "limit", in.Limit, "`lines` to show, up to 500")
	cmd.Flags().StringVar(&in.Cursor, "cursor", "", "continue from an earlier page")
	return cmd
}

func (r *runner) unlockCommand() *cobra.Command {
	return r.newCommand("unlock", "Settle a deployment that was interrupted", cobra.NoArgs,
		func(ctx context.Context, s *session, _ []string) (result, error) {
			cleared, err := s.engine.ClearStaleLock(ctx, s.root)
			text := "No deployment needs to be settled."
			if cleared {
				text = "The interrupted deployment is settled. Run getspin status to see what is live."
			}
			return result{data: map[string]any{"cleared": cleared}, text: text}, err
		})
}

func (r *runner) stateCommand() *cobra.Command {
	return newGroup("state", "Back up or restore local state",
		r.newCommand("export <file>", "Write an encrypted backup", cobra.ExactArgs(1),
			func(ctx context.Context, s *session, args []string) (result, error) {
				in, err := s.backup(ctx, args[0], true)
				if err != nil {
					return result{}, err
				}
				err = s.engine.ExportState(ctx, in)
				return result{
					data: map[string]any{"path": in.Path},
					text: fmt.Sprintf("Saved %s\nKeep it, and the passphrase, somewhere other than this computer.", terminal.Clean(in.Path)),
				}, err
			}),
		r.newCommand("import <file>", "Restore a backup", cobra.ExactArgs(1),
			func(ctx context.Context, s *session, args []string) (result, error) {
				in, err := s.backup(ctx, args[0], false)
				if err != nil {
					return result{}, err
				}
				differences, err := s.engine.ImportState(ctx, in)
				text := "State restored. Stop using getSpin for this project on any other machine."
				if len(differences) > 0 {
					text += "\nDifferences from the real cloud resources:"
				}
				for _, d := range differences {
					text += "\n  " + terminal.Clean(d)
				}
				return result{data: map[string]any{"differences": slices.Concat([]string{}, differences)}, text: text}, err
			}),
	)
}

const passphraseVariable = "GETSPIN_STATE_PASSPHRASE"

// backup reads the passphrase from the environment or a hidden prompt, never from an
// argument, which other programs could see.
func (s *session) backup(ctx context.Context, file string, confirm bool) (engine.BackupInput, error) {
	if !filepath.IsAbs(file) {
		file = filepath.Join(s.Dir, file)
	}
	in := engine.BackupInput{ProjectRoot: s.root, Path: file, Passphrase: s.Getenv(passphraseVariable)}
	if in.Passphrase != "" {
		return in, in.Validate()
	}
	if !s.interactive {
		return in, &domain.Error{Code: domain.CodeInvalidInput, Message: "A passphrase is needed.", NextStep: "Set " + passphraseVariable + "."}
	}
	var err error
	if in.Passphrase, err = s.Prompt.Secret(ctx, fmt.Sprintf("Passphrase (at least %d characters)", engine.MinPassphrase)); err != nil {
		return in, err
	}
	if err := in.Validate(); err != nil || !confirm {
		return in, err
	}
	repeated, err := s.Prompt.Secret(ctx, "Repeat the passphrase")
	if err == nil && repeated != in.Passphrase {
		err = domain.Errorf(domain.CodeInvalidInput, "The passphrases do not match.")
	}
	return in, err
}
