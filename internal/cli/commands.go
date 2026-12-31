package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"getspin/internal/config"
	"getspin/internal/domain"
	"getspin/internal/engine"
	"getspin/internal/mcpserver"
	"getspin/internal/present"
	"getspin/internal/terminal"
	"getspin/internal/workspace"
)

type action func(ctx context.Context, s *session, args []string) (result, error)

func (r *runner) rootCommand() *cobra.Command {
	root := &cobra.Command{
		Use: "getspin", Short: "Build an application in a sandbox on your machine and deploy it to your own cloud account.",
		Version: r.env.Version, SilenceErrors: true, SilenceUsage: true,
	}
	root.SetOut(r.env.Stdout)
	root.SetErr(r.env.Stderr)
	flags := root.PersistentFlags()
	flags.StringVar(&r.project, "project", "", "project `directory` (default: current directory)")
	flags.Bool("json", false, "print one JSON result and never prompt")
	flags.BoolVar(&r.nonInteractive, "non-interactive", false, "never prompt")
	root.AddCommand(
		r.setupCommand(), r.doctorCommand(), r.analyzeCommand(), r.initCommand(), r.connectCommand(),
		r.withDashboard(r.planCommand()), r.withDashboard(r.deployCommand()), r.approveCommand(),
		r.withDashboard(r.rollbackCommand()), r.withDashboard(r.destroyCommand()), r.dashboardCommand(),
		r.statusCommand(), r.historyCommand(), r.logsCommand(), r.unlockCommand(), r.stateCommand(), r.mcpCommand(),
	)
	return root
}

// newCommand returns a command that runs do. Args checks run before anything else.
func (r *runner) newCommand(use, short string, args cobra.PositionalArgs, do action) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, Args: args, RunE: func(cmd *cobra.Command, args []string) error {
		return r.execute(cmd.Context(), func(ctx context.Context, s *session) (result, error) { return do(ctx, s, args) })
	}}
}

// newGroup returns a command that only contains others.
func newGroup(use, short string, children ...*cobra.Command) *cobra.Command {
	group := &cobra.Command{Use: use, Short: short, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return fmt.Errorf("choose a command: see %s --help", cmd.CommandPath())
	}}
	group.AddCommand(children...)
	return group
}

// choiceFlag is a flag that accepts only listed values.
type choiceFlag[T ~string] struct {
	value   *T
	allowed []T
}

func (f choiceFlag[T]) String() string {
	if f.value == nil {
		return ""
	}
	return string(*f.value)
}
func (f choiceFlag[T]) Type() string { return "choice" }
func (f choiceFlag[T]) Set(value string) error {
	if !slices.Contains(f.allowed, T(value)) {
		names := make([]string, len(f.allowed))
		for i, a := range f.allowed {
			names[i] = string(a)
		}
		return errors.New("must be one of: " + strings.Join(names, ", "))
	}
	*f.value = T(value)
	return nil
}

func repositoryRoot(dir string) string { return workspace.Root(dir) }

func (r *runner) analyzeCommand() *cobra.Command {
	return r.newCommand("analyze", "Show what getSpin detects about the project", cobra.NoArgs,
		func(ctx context.Context, s *session, _ []string) (result, error) {
			spec, err := s.engine.AnalyzeProject(ctx, s.dir)
			return result{data: spec, text: renderSpec(spec)}, err
		})
}

func (r *runner) initCommand() *cobra.Command {
	var options initOptions
	cmd := r.newCommand("init", "Analyze the project and create "+domain.ConfigFile, cobra.NoArgs,
		func(ctx context.Context, s *session, _ []string) (result, error) {
			path, spec, err := s.initialize(ctx, options)
			return result{
				data: map[string]any{"path": path, "project": spec},
				text: fmt.Sprintf("Created %s\nIt must be on the branch you deploy. getspin deploy will offer a pull request for it.", terminal.Clean(path)),
			}, err
		})
	flags := cmd.Flags()
	flags.StringVar(&options.accountID, "account-id", "", "AWS account `ID`")
	flags.StringVar(&options.region, "region", "", "AWS `region`")
	flags.StringVar(&options.branch, "branch", "", "`branch` to deploy")
	flags.StringVar(&options.runtime, "runtime", "", "build `runtime`, such as node@24")
	flags.StringVar(&options.install, "install", "", "`command` that installs dependencies")
	flags.StringVar(&options.command, "build-command", "", "`command` that builds the application")
	flags.StringVar(&options.output, "output", "", "`directory` the build writes to")
	flags.Var(choiceFlag[domain.Routing]{&options.routing, []domain.Routing{domain.RoutingSPA, domain.RoutingMultiPage}}, "routing", "how page paths are served: spa or multi_page")
	flags.StringArrayVar(&options.env, "env", nil, "public build variable, as `NAME=value` (repeatable)")
	flags.StringArrayVar(&options.envFrom, "env-from", nil, "build variable read from the deploying machine, as `NAME[=SOURCE]` (repeatable)")
	flags.BoolVar(&options.force, "force", false, "replace an existing "+domain.ConfigFile)
	return cmd
}

func (r *runner) connectCommand() *cobra.Command {
	onlyAWS := func(cmd *cobra.Command, args []string) error {
		if err := cobra.ExactArgs(1)(cmd, args); err != nil {
			return err
		}
		if args[0] != string(domain.ProviderAWS) {
			return errors.New("only aws is supported")
		}
		return nil
	}
	return r.newCommand("connect aws", "Check the connection to a cloud provider", onlyAWS,
		func(ctx context.Context, s *session, _ []string) (result, error) {
			auth, err := s.engine.CheckCloudAuth(ctx, s.root)
			text := fmt.Sprintf("Connected to AWS account %s in %s as %s", auth.AccountID, auth.Region, terminal.Clean(auth.Identity))
			if auth.UsesPermanentKeys {
				text += "\nWarning: this profile uses permanent access keys. A short-lived login is safer."
			}
			return result{data: auth, text: text}, err
		})
}

// sourceFlags are shared by plan and deploy.
type sourceFlags struct {
	branch       string
	localChanges domain.LocalChangePolicy
}

func (f *sourceFlags) register(cmd *cobra.Command) {
	policies := []domain.LocalChangePolicy{domain.LocalChangesAsk, domain.LocalChangesIgnore, domain.LocalChangesFail}
	cmd.Flags().StringVar(&f.branch, "branch", "", "`branch` to deploy instead of the configured one")
	cmd.Flags().Var(choiceFlag[domain.LocalChangePolicy]{&f.localChanges, policies}, "local-changes", "what to do with changes that are not on the branch: ask, ignore or fail")
}

// deployment combines the flags with the configuration file.
func (f *sourceFlags) deployment(s *session) (*deployment, error) {
	d := &deployment{session: s, source: engine.SourceInput{ProjectRoot: s.root, Branch: f.branch}, localChanges: f.localChanges}
	if d.localChanges != "" {
		return d, nil
	}
	cfg, err := config.Load(workspace.ConfigPath(s.root))
	switch {
	case domain.HasCode(err, domain.CodeConfigMissing):
		d.localChanges = domain.LocalChangesAsk
	case err != nil:
		return nil, err
	default:
		d.localChanges = cfg.Source.LocalChanges
	}
	return d, nil
}

func (r *runner) planCommand() *cobra.Command {
	var source sourceFlags
	cmd := r.newCommand("plan", "Build and show the deployment plan without applying it", cobra.NoArgs,
		func(ctx context.Context, s *session, _ []string) (result, error) {
			d, err := source.deployment(s)
			if err != nil {
				return result{}, err
			}
			return d.planOnly(ctx)
		})
	source.register(cmd)
	return cmd
}

func (r *runner) deployCommand() *cobra.Command {
	var (
		source         sourceFlags
		planID         string
		approveRelease bool
	)
	cmd := r.newCommand("deploy", "Build, review and deploy", cobra.NoArgs,
		func(ctx context.Context, s *session, _ []string) (result, error) {
			d, err := source.deployment(s)
			if err != nil {
				return result{}, err
			}
			d.approveRelease = approveRelease
			return d.run(ctx, domain.PlanID(planID))
		})
	source.register(cmd)
	cmd.Flags().StringVar(&planID, "plan", "", "deploy an existing plan, by `ID`")
	cmd.Flags().BoolVar(&approveRelease, "approve-release", false, "approve a routine release that changes no infrastructure")
	cmd.MarkFlagsMutuallyExclusive("plan", "branch")
	cmd.MarkFlagsMutuallyExclusive("plan", "local-changes")
	return cmd
}

func (r *runner) approveCommand() *cobra.Command {
	return r.newCommand("approve <request-id>", "Review and approve a pending action", cobra.ExactArgs(1),
		func(ctx context.Context, s *session, args []string) (result, error) {
			request, err := s.approvals.Request(ctx, s.root, domain.RequestID(args[0]))
			if err != nil {
				return result{}, err
			}
			if !s.interactive {
				return result{}, &domain.Error{
					Code: domain.CodeApprovalRequired, Message: "Approval needs a person at a terminal.",
					NextStep: fmt.Sprintf("Run getspin approve %s in a terminal.", request.RequestID),
				}
			}
			agreed, method, err := s.askDeveloper(ctx, request)
			if err != nil {
				return result{}, err
			}
			if !agreed {
				return result{}, cancelled{"Not approved."}
			}
			approval, err := s.approvals.Approve(ctx, s.root, request.RequestID, method)
			return result{data: approval, text: fmt.Sprintf("Approved until %s. Run the original action again.", present.Time(approval.ExpiresAt))}, err
		})
}

func (r *runner) rollbackCommand() *cobra.Command {
	return r.newCommand("rollback [release-id]", "Restore an earlier release (default: the previous one)", cobra.MaximumNArgs(1),
		func(ctx context.Context, s *session, args []string) (result, error) {
			var target domain.ReleaseID
			if len(args) == 1 {
				target = domain.ReleaseID(args[0])
			}
			id, err := withApproval(ctx, s, false, func() (domain.DeploymentID, error) { return s.engine.Rollback(ctx, s.root, target) })
			if err != nil {
				return result{}, err
			}
			status, err := s.follow(ctx, id)
			return result{data: status, text: fmt.Sprintf("Rolled back to %s and verified: %s", status.ReleaseID, terminal.Clean(status.URL))}, err
		})
}

func (r *runner) destroyCommand() *cobra.Command {
	return r.newCommand("destroy", "Delete the project's cloud resources", cobra.NoArgs,
		func(ctx context.Context, s *session, _ []string) (result, error) {
			id, err := withApproval(ctx, s, false, func() (domain.DeploymentID, error) { return s.engine.Destroy(ctx, s.root) })
			if err != nil {
				return result{}, err
			}
			status, err := s.follow(ctx, id)
			return result{data: status, text: "All recorded resources were deleted."}, err
		})
}

func (r *runner) mcpCommand() *cobra.Command {
	pluginAPI, anyProject := 0, false
	// These write only what the caller's protocol expects, so they do not use execute.
	start := &cobra.Command{Use: "start", Short: "Start the local MCP server for this project", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		r.started = true
		s, err := r.newSession()
		if err != nil {
			return err
		}
		// The client can close while a deployment runs.
		defer s.finish(cmd.Context())
		root := s.root
		if anyProject {
			root = ""
		}
		return mcpserver.Serve(cmd.Context(), mcpserver.Options{
			Version: r.env.Version, Engine: s.engine, Approvals: s.approvals, Root: root, FindRoot: repositoryRoot, Simulated: r.env.Simulated, PluginAPI: pluginAPI,
			Dashboard: r.dashboardForAgent(), Started: s.followed.add, Answers: s.Answers,
		}, r.env.Stdin, writeCloser{r.env.Stdout})
	}}
	start.Flags().IntVar(&pluginAPI, "plugin-api", 0, "version that the plugin needs")
	start.Flags().BoolVar(&anyProject, "any-project", false, "let every call name its project, for AI tools that do not say which one is open")
	guard := &cobra.Command{Use: "guard", Short: "Check a shell command for the Claude Code plugin", Hidden: true, Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		r.started = true
		return mcpserver.Guard(r.env.Stdin, r.env.Stdout)
	}}
	return newGroup("mcp", "AI agent integration", start, guard)
}

type writeCloser struct{ io.Writer }

func (writeCloser) Close() error { return nil }
