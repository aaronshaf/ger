package cli

import (
	"bytes"
	"context"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/mcp"
)

const minCLIPollInterval = 5 * time.Second

func newMCPCmd(env *Env) *cobra.Command {
	var readOnly bool
	var pollInterval time.Duration
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Run a stdio Model Context Protocol (MCP) server for AI agents",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("poll-interval") && pollInterval < minCLIPollInterval {
				return apperr.New(apperr.KindUsage, "--poll-interval must be at least %s to avoid overloading Gerrit", minCLIPollInterval)
			}
			runner := func(ctx context.Context, args []string, stdin, workDir, profile string) (string, string, int) {
				var outBuf, errBuf bytes.Buffer
				wd := env.WorkDir
				if strings.TrimSpace(workDir) != "" {
					wd = workDir
				}
				prof := env.Profile
				if strings.TrimSpace(profile) != "" {
					prof = profile
				}
				childEnv := &Env{
					Stdin:   strings.NewReader(stdin),
					Stdout:  &outBuf,
					Stderr:  &errBuf,
					WorkDir: wd,
					Profile: prof,
					Version: env.Version,
					Sleep:   env.Sleep,
					Now:     env.Now,
				}
				code := Execute(ctx, args, childEnv)
				return outBuf.String(), errBuf.String(), code
			}
			opts := []mcp.Option{
				mcp.WithReadOnly(readOnly),
				mcp.WithPollInterval(pollInterval),
			}
			if env.Now != nil {
				opts = append(opts, mcp.WithNow(env.Now))
			}
			srv := mcp.NewServer(env.Version, runner, opts...)
			if err := srv.Serve(cmd.Context(), env.Stdin, env.Stdout); err != nil {
				if cmd.Context().Err() != nil {
					return cmd.Context().Err()
				}
				return apperr.Wrap(apperr.KindInternal, err, "MCP server error: %v", err)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&readOnly, "read-only", false, "Expose only read-only MCP tools and reject mutating tool calls")
	cmd.Flags().DurationVar(&pollInterval, "poll-interval", 30*time.Second, "Polling interval for MCP resource subscriptions and event streams (minimum 5s)")
	return cmd
}
