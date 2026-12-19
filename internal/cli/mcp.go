package cli

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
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
	var httpAddr, extensionsPath string
	var allowOrigins []string
	var maxConcurrent int
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Run a stdio Model Context Protocol (MCP) server for AI agents",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("poll-interval") && pollInterval < minCLIPollInterval {
				return apperr.New(apperr.KindUsage, "--poll-interval must be at least %s to avoid overloading Gerrit", minCLIPollInterval)
			}
			if httpAddr == "" && (len(allowOrigins) > 0 || cmd.Flags().Changed("max-concurrent")) {
				return apperr.New(apperr.KindUsage, "--allow-origin and --max-concurrent require --http")
			}
			if maxConcurrent < 0 {
				return apperr.New(apperr.KindUsage, "--max-concurrent must not be negative")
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
			if extensionsPath != "" {
				exts, err := mcp.LoadExtensions(extensionsPath)
				if err != nil {
					return apperr.Wrap(apperr.KindUsage, err, "%v", err)
				}
				opts = append(opts, mcp.WithExtensions(exts))
			}
			srv := mcp.NewServer(env.Version, runner, opts...)
			var err error
			if httpAddr != "" {
				err = srv.ServeHTTP(cmd.Context(), mcp.HTTPConfig{
					Addr:           httpAddr,
					Token:          os.Getenv("GER_MCP_TOKEN"),
					AllowedOrigins: allowOrigins,
					MaxConcurrent:  maxConcurrent,
				}, func(a net.Addr) { fmt.Fprintf(env.Stderr, "ger mcp listening on http://%s/mcp\n", a) })
			} else {
				err = srv.Serve(cmd.Context(), env.Stdin, env.Stdout)
			}
			if err != nil {
				if cmd.Context().Err() != nil {
					return cmd.Context().Err()
				}
				return apperr.Wrap(apperr.KindInternal, err, "MCP server error: %v", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&httpAddr, "http", "", "Serve Streamable HTTP on this address (for example 127.0.0.1:8787) instead of stdio. Non-loopback addresses need GER_MCP_TOKEN")
	cmd.Flags().StringArrayVar(&allowOrigins, "allow-origin", nil, "Extra browser Origin accepted by --http (loopback origins are always accepted)")
	cmd.Flags().IntVar(&maxConcurrent, "max-concurrent", 0, "Maximum simultaneous --http requests (default 8)")
	cmd.Flags().StringVar(&extensionsPath, "extensions", "", "JSON file that defines extra REST-backed tools, for example Gerrit plugin endpoints")
	cmd.Flags().BoolVar(&readOnly, "read-only", false, "Expose only read-only MCP tools and reject mutating tool calls")
	cmd.Flags().DurationVar(&pollInterval, "poll-interval", 30*time.Second, "Polling interval for MCP resource subscriptions and event streams (minimum 5s)")
	return cmd
}
