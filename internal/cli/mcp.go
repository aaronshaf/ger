package cli

import (
	"bytes"
	"context"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/mcp"
)

func newMCPCmd(env *Env) *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Run a stdio Model Context Protocol (MCP) server for AI agents",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			srv := mcp.NewServer(env.Version, func(ctx context.Context, args []string, stdin, workDir, profile string) (string, string, int) {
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
			})
			if err := srv.Serve(cmd.Context(), env.Stdin, env.Stdout); err != nil {
				if cmd.Context().Err() != nil {
					return cmd.Context().Err()
				}
				return apperr.Wrap(apperr.KindInternal, err, "MCP server error: %v", err)
			}
			return nil
		},
	}
}
