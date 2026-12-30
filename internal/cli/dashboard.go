package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"getspin/internal/domain"
	"getspin/internal/terminal"
)

// dashboardSetting turns the automatic start off for good.
const dashboardSetting = "GETSPIN_DASHBOARD"

// Dashboard is the page that shows deployments in the browser.
type Dashboard interface {
	// Start returns the private address of the dashboard, and whether it had to be
	// started. A port of 0 means any.
	Start(ctx context.Context, port int) (address string, started bool, err error)
	// Stop returns false when there was nothing to stop.
	Stop(ctx context.Context) (bool, error)
	// Serve is the dashboard itself, and returns when it is stopped.
	Serve(ctx context.Context, port int) error
}

func (r *runner) dashboardCommand() *cobra.Command {
	port, noBrowser := 0, false
	checkPort := func(*cobra.Command, []string) error {
		if port != 0 && (port < 1024 || port > 65535) {
			return errors.New("the port must be from 1024 to 65535")
		}
		return nil
	}
	cmd := r.newCommand("dashboard", "Show deployments, stages and logs in the browser", cobra.NoArgs,
		func(ctx context.Context, s *session, _ []string) (result, error) {
			address, started, err := s.Dashboard.Start(ctx, port)
			if err != nil {
				return result{}, err
			}
			if s.interactive && !noBrowser {
				s.openBrowser(ctx, address)
			}
			state := "is already running"
			if started {
				state = "is running"
			}
			return result{
				data: map[string]any{"url": address, "started": started},
				text: fmt.Sprintf("The dashboard %s: %s\nThe link is private to you. To stop the dashboard: getspin dashboard stop", state, address),
			}, nil
		})
	cmd.PreRunE = checkPort
	cmd.Flags().IntVar(&port, "port", 0, "`port` on localhost (default: 7746, or the next free one)")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "only print the link")

	stop := r.newCommand("stop", "Stop the dashboard", cobra.NoArgs,
		func(ctx context.Context, s *session, _ []string) (result, error) {
			stopped, err := s.Dashboard.Stop(ctx)
			text := "The dashboard was not running."
			if stopped {
				text = "The dashboard is stopped. Deployments are not affected."
			}
			return result{data: map[string]any{"stopped": stopped}, text: text}, err
		})
	serve := &cobra.Command{Use: "serve", Short: "Run the dashboard in this process", Hidden: true, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		r.started = true
		return r.env.Dashboard.Serve(cmd.Context(), port)
	}}
	serve.Flags().IntVar(&port, "port", 0, "`port` on localhost")
	cmd.AddCommand(stop, serve)
	return cmd
}

// openBrowser does its best: the developer has the link in any case. The link holds a
// key, and other users can see the arguments of a program, so it goes through a file.
func (s *session) openBrowser(ctx context.Context, address string) {
	if s.Platform != "darwin" || s.WriteLink == nil {
		return
	}
	if file, err := s.WriteLink(address); err == nil {
		_, _ = s.Runner.Run(ctx, s.dir, "open", file)
	}
}

// withDashboard adds the flag that keeps a command from starting the dashboard.
func (r *runner) withDashboard(cmd *cobra.Command) *cobra.Command {
	cmd.Flags().BoolVar(&r.noDashboard, "no-dashboard", false, "do not start the dashboard (or set "+dashboardSetting+"=off)")
	return cmd
}

func (r *runner) wantsDashboard() bool {
	return r.env.Dashboard != nil && !r.noDashboard && !strings.EqualFold(r.env.Getenv(dashboardSetting), "off")
}

// showDashboard starts the dashboard for the first deployment that a command follows.
// Scripts do not get one. A deployment never fails because of it.
func (s *session) showDashboard(ctx context.Context) {
	if !s.autoDashboard || !s.interactive {
		return
	}
	s.autoDashboard = false
	address, _, err := s.Dashboard.Start(ctx, 0)
	if err != nil {
		message := "it did not start"
		var known *domain.Error
		if errors.As(err, &known) {
			message = known.Message
		}
		s.info("The dashboard is not available: " + terminal.Clean(message))
		return
	}
	s.info("Watch it in the browser: " + address)
}

// dashboardForAgent returns what the MCP server calls when a deployment begins, or nil.
func (r *runner) dashboardForAgent() func(context.Context) string {
	if !r.wantsDashboard() {
		return nil
	}
	return func(ctx context.Context) string {
		address, _, err := r.env.Dashboard.Start(ctx, 0)
		if err != nil {
			return ""
		}
		return address
	}
}
