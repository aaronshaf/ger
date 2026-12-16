// Package cli wires ger's Cobra commands to config, gerrit, git, and output.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/config"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/git"
	"github.com/aaronshaf/ger/internal/output"
)

// Version is set at build time with -ldflags "-X github.com/aaronshaf/ger/internal/cli.Version=...".
var Version = ""

var (
	readBuildInfo   = debug.ReadBuildInfo
	isTerminal      = term.IsTerminal
	readPassword    = term.ReadPassword
	newGerritClient = gerrit.NewClient
)

func resolveVersion() string {
	if Version != "" {
		return Version
	}
	if bi, ok := readBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}

// Env carries process-level dependencies so every command can be unit-tested
// without touching global os.Stdin/os.Stdout/os.Stderr.
type Env struct {
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	WorkDir string
	Profile string
	Version string
	// Sleep overrides time-based sleeps in tests (e.g. build-status --watch).
	Sleep func(context.Context, time.Duration) error
	// Now overrides time.Now in tests.
	Now func() time.Time
}

func (e *Env) outStyle() output.Styler { return output.NewStyler(e.Stdout) }
func (e *Env) errStyle() output.Styler { return output.NewStyler(e.Stderr) }

func (e *Env) println(s string) { fmt.Fprintln(e.Stdout, s) }
func (e *Env) printf(format string, args ...any) {
	fmt.Fprintf(e.Stdout, format, args...)
}
func (e *Env) warnf(format string, args ...any) {
	fmt.Fprintf(e.Stderr, format, args...)
}

func (e *Env) sleep(ctx context.Context, d time.Duration) error {
	if e.Sleep != nil {
		return e.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (e *Env) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Env) repoRemoteHosts(ctx context.Context) []string {
	seen := map[string]bool{}
	var hosts []string
	for _, dir := range []string{"fetch", "push"} {
		for _, rawURL := range git.Remotes(ctx, e.WorkDir, dir) {
			h := git.ExtractRemoteHostname(rawURL)
			if h != "" && !seen[h] {
				seen[h] = true
				hosts = append(hosts, h)
			}
		}
	}
	return hosts
}

func (e *Env) readConfig(ctx context.Context, warn io.Writer) (*config.Config, error) {
	opts := config.ReadOptions{Profile: e.Profile}
	if strings.TrimSpace(opts.Profile) == "" && strings.TrimSpace(os.Getenv("GER_PROFILE")) == "" {
		opts.RemoteHosts = e.repoRemoteHosts(ctx)
	}
	return config.ReadWithOptions(warn, opts)
}

func (e *Env) client() (*gerrit.Client, *config.Config, error) {
	cfg, err := e.readConfig(context.Background(), e.Stderr)
	if err != nil {
		return nil, nil, err
	}
	client, err := newGerritClient(cfg, "ger/"+e.Version)
	if err != nil {
		return nil, nil, err
	}
	return client, cfg, nil
}

// resolveChangeID uses arg if non-empty, otherwise auto-detects from HEAD commit.
func (e *Env) resolveChangeID(ctx context.Context, arg string) (string, error) {
	if strings.TrimSpace(arg) != "" {
		return gerrit.ExtractChangeNumber(arg), nil
	}
	return git.ChangeIDFromHead(ctx, e.WorkDir)
}

// readPipedStdin reads all data from e.Stdin unless it is an interactive TTY.
func (e *Env) readPipedStdin(ctx context.Context) (string, bool, error) {
	if e.Stdin == nil {
		return "", false, nil
	}
	if f, ok := e.Stdin.(*os.File); ok {
		if fd := f.Fd(); fd <= math.MaxInt && isTerminal(int(fd)) {
			return "", false, nil
		}
	}
	type res struct {
		data []byte
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		b, err := io.ReadAll(e.Stdin)
		ch <- res{b, err}
	}()
	select {
	case <-ctx.Done():
		return "", false, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return "", false, apperr.Wrap(apperr.KindInternal, r.err, "Failed to read stdin: %v", r.err)
		}
		return strings.TrimPrefix(string(r.data), "\uFEFF"), true, nil
	}
}

func checkFormatFlags(jsonOut, xmlOut bool) error {
	if jsonOut && xmlOut {
		return apperr.New(apperr.KindUsage, "--xml and --json are mutually exclusive")
	}
	return nil
}

// xmlResultTag returns the XML error wrapper tag for a Cobra command.
func xmlResultTag(cmd *cobra.Command) string {
	if cmd == nil {
		return "error_result"
	}
	if cmd.Annotations != nil {
		if tag, ok := cmd.Annotations["xmlTag"]; ok && tag != "" {
			return tag
		}
	}
	name := strings.ReplaceAll(cmd.Name(), "-", "_")
	return name + "_result"
}

func setXMLTag(cmd *cobra.Command, tag string) {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations["xmlTag"] = tag
}

// normalizeVoteArgs rewrites Commander-style `--label Name Value` pairs into
// `--label Name=Value` so pflag handles both syntaxes (including negative scores).
func normalizeVoteArgs(args []string) []string {
	if len(args) == 0 {
		return args
	}
	// Only apply when the subcommand is "vote" or "review".
	subIdx := -1
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if a == "--profile" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		subIdx = i
		break
	}
	if subIdx < 0 || subIdx >= len(args) || (args[subIdx] != "vote" && args[subIdx] != "review") {
		return args
	}

	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			out = append(out, args[i:]...)
			break
		}
		if args[i] == "--label" && i+2 < len(args) {
			name := args[i+1]
			val := args[i+2]
			if !strings.ContainsAny(name, "=:") {
				if _, err := strconv.Atoi(val); err == nil {
					out = append(out, "--label", name+"="+val)
					i += 2
					continue
				}
			}
		}
		out = append(out, args[i])
	}
	return out
}

// Execute runs the ger CLI and returns the process exit code.
func Execute(ctx context.Context, args []string, env *Env) int {
	if env.Stdin == nil {
		env.Stdin = strings.NewReader("")
	}
	if env.Stdout == nil {
		env.Stdout = io.Discard
	}
	if env.Stderr == nil {
		env.Stderr = io.Discard
	}
	env.Version = resolveVersion()
	out := &errWriter{w: env.Stdout}
	env.Stdout = out

	root := newRoot(env)
	root.SetArgs(normalizeVoteArgs(args))
	root.SetOut(env.Stdout)
	root.SetErr(env.Stderr)

	cmd, err := root.ExecuteContextC(ctx)
	if err == nil {
		if out.err != nil && !errors.Is(out.err, syscall.EPIPE) {
			fmt.Fprintf(env.Stderr, "✗ Error: could not write output: %v\n", out.err)
			return apperr.ExitIO
		}
		return apperr.ExitOK
	}

	if errors.Is(err, context.Canceled) {
		return apperr.ExitInterrupted
	}

	if ae, ok := apperr.As(err); ok && ae.Silent {
		return apperr.ExitCode(err)
	}

	if _, ok := apperr.As(err); !ok {
		err = apperr.New(apperr.KindUsage, "%s", strings.TrimPrefix(err.Error(), "Error: "))
	}

	env.reportError(cmd, err)
	return apperr.ExitCode(err)
}

func (e *Env) reportError(cmd *cobra.Command, err error) {
	jsonFlag := false
	xmlFlag := false
	if cmd != nil {
		if f := cmd.Flags().Lookup("json"); f != nil && f.Value.String() == "true" {
			jsonFlag = true
		}
		if f := cmd.Flags().Lookup("xml"); f != nil && f.Value.String() == "true" {
			xmlFlag = true
		}
	}
	switch {
	case jsonFlag && !xmlFlag:
		fmt.Fprintln(e.Stdout, output.ErrorJSON(err.Error()))
	case xmlFlag && !jsonFlag:
		fmt.Fprintln(e.Stdout, output.ErrorXML(xmlResultTag(cmd), err.Error()))
	default:
		fmt.Fprintf(e.Stderr, "✗ Error: %s\n", err.Error())
	}
}

func newRoot(env *Env) *cobra.Command {
	root := &cobra.Command{
		Use:           "ger",
		Short:         "Gerrit Code Review CLI",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       env.Version,
		Long: `ger — Fast, API-driven Gerrit Code Review CLI.

CHANGE-ID FORMATS
  Accepts numeric change numbers (12345), full Change-Ids (I1234abc...), or Gerrit URLs.
  Many commands auto-detect from HEAD commit's Change-Id footer when omitted.

OUTPUT FORMATS
  --json    Structured JSON output for programmatic consumption
  --xml     XML with CDATA-wrapped content, optimized for LLM consumption
  (default) Human-readable terminal output

AUTO-DETECTION
  Commands that auto-detect from HEAD's Change-Id footer when change-id is omitted:
` + autoDetectCommandsHelp,
	}
	root.SetOut(env.Stdout)
	root.SetErr(env.Stderr)
	root.SetVersionTemplate("{{.Version}}\n")
	root.CompletionOptions.HiddenDefaultCmd = false
	root.PersistentFlags().StringVar(&env.Profile, "profile", env.Profile, "Named config profile from ~/.ger/config.json (overrides GER_PROFILE and git remote auto-matching)")

	root.AddCommand(
		newSetupCmd(env),
		newInitCmd(env),
		newStatusCmd(env),
		newDoctorCmd(env),
		newProfilesCmd(env),
		newMCPCmd(env),
		newShowCmd(env),
		newDiffCmd(env),
		newCatCmd(env),
		newRevisionsCmd(env),
		newRelatedCmd(env),
		newCommentsCmd(env),
		newCommentCmd(env),
		newDraftsCmd(env),
		newReviewCmd(env),
		newListCmd(env),
		newMineCmd(env),
		newIncomingCmd(env),
		newTeamCmd(env),
		newSearchCmd(env),
		newAbandonCmd(env),
		newRestoreCmd(env),
		newSetReadyCmd(env),
		newSetWIPCmd(env),
		newPrivateCmd(env),
		newRebaseCmd(env),
		newRevertCmd(env),
		newMoveCmd(env),
		newCherryPickCmd(env),
		newSubmitCmd(env),
		newTopicCmd(env),
		newHashtagsCmd(env),
		newAttentionCmd(env),
		newVoteCmd(env),
		newFilesCmd(env),
		newReviewersCmd(env),
		newAddReviewerCmd(env),
		newRemoveReviewerCmd(env),
		newProjectsCmd(env),
		newGroupsCmd(env),
		newGroupsShowCmd(env),
		newGroupsMembersCmd(env),
		newAccountsCmd(env),
		newAccessCmd(env),
		newConfigCmd(env),
		newPluginsCmd(env),
		newAPICmd(env),
		newRetriggerCmd(env),
		newBuildStatusCmd(env),
		newExtractURLCmd(env),
		newFailuresCmd(env),
		newInstallHookCmd(env),
		newPushCmd(env),
		newCheckoutCmd(env),
		newCherryCmd(env),
		newOpenCmd(env),
		newTreeCmd(env),
		newTreesCmd(env),
		newWorkspaceCmd(env),
		newAnalyzeCmd(env),
		newUpdateCmd(env),
	)
	attachChangesExtCmds(root, env)

	root.InitDefaultCompletionCmd()
	registerCommandGroups(root)
	return root
}

type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) Write(p []byte) (int, error) {
	n, err := e.w.Write(p)
	if err != nil && e.err == nil {
		e.err = err
	}
	return n, err
}

// Unwrap exposes the underlying writer so terminal detection sees through it.
func (e *errWriter) Unwrap() io.Writer {
	return e.w
}
