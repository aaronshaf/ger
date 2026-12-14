// Package git wraps local git subprocess operations used by ger commands.
package git

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/aaronshaf/ger/internal/apperr"
)

var (
	changeIDLineRe = regexp.MustCompile(`(?im)^Change-Id:\s*(I[0-9a-f]{40})\s*$`)
	gitSafeRe      = regexp.MustCompile(`^[a-zA-Z0-9_\-/.]+$`)
	gerritRefRe    = regexp.MustCompile(`^refs/changes/\d{2}/\d+/\d+$`)
	remoteLineRe   = regexp.MustCompile(`^(\S+)\s+(\S+)\s+\((fetch|push)\)$`)
)

// ExtractChangeIDFromMessage parses a Gerrit Change-Id footer from a commit message.
func ExtractChangeIDFromMessage(message string) string {
	m := changeIDLineRe.FindStringSubmatch(message)
	if len(m) > 1 {
		return m[1]
	}
	return ""
}

// ValidateGitSafe verifies that a git identifier (branch, remote) contains no
// unsafe characters or leading dashes.
func ValidateGitSafe(value, fieldName string) error {
	if value == "" || strings.HasPrefix(value, "-") || strings.Contains(value, "..") || !gitSafeRe.MatchString(value) {
		sanitized := value
		if len(sanitized) > 30 {
			sanitized = sanitized[:30] + "..."
		}
		return apperr.New(apperr.KindValidation, "%s contains invalid characters: %s", fieldName, sanitized)
	}
	return nil
}

// ValidateGerritRef verifies that ref matches refs/changes/XX/XXXXX/X.
func ValidateGerritRef(ref string) error {
	if !gerritRefRe.MatchString(ref) {
		sanitized := ref
		if len(sanitized) > 40 {
			sanitized = sanitized[:40] + "..."
		}
		return apperr.New(apperr.KindValidation, "Invalid Gerrit ref format: %s", sanitized)
	}
	return nil
}

// Run executes git with args in dir (if non-empty) and returns trimmed stdout.
func Run(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", apperr.Wrap(apperr.KindGit, err, "%s", msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// RunCombined executes git with args and returns combined stdout+stderr and error.
func RunCombined(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// RunStreaming executes git wiring stdout/stderr to the provided writers.
func RunStreaming(ctx context.Context, dir string, stdin io.Reader, stdout, stderr io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return apperr.Wrap(apperr.KindGit, err, "git %s failed: %v", strings.Join(args, " "), err)
	}
	return nil
}

// IsRepo reports whether dir (or cwd) is inside a git repository.
func IsRepo(ctx context.Context, dir string) bool {
	_, err := Run(ctx, dir, "rev-parse", "--git-dir")
	return err == nil
}

// GitDir returns the absolute path to the .git directory.
func GitDir(ctx context.Context, dir string) (string, error) {
	out, err := Run(ctx, dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", apperr.New(apperr.KindGit, "Not in a git repository")
	}
	return out, nil
}

// RepoRoot returns the top-level working tree directory.
func RepoRoot(ctx context.Context, dir string) (string, error) {
	out, err := Run(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", apperr.New(apperr.KindGit, "Not in a git repository")
	}
	return out, nil
}

// MainRepoRoot returns the main repository root (resolving through worktrees
// using --git-common-dir so commands run inside a worktree still find .ger).
func MainRepoRoot(ctx context.Context, dir string) (string, error) {
	commonDir, err := Run(ctx, dir, "rev-parse", "--git-common-dir")
	if err != nil {
		return RepoRoot(ctx, dir)
	}
	if !filepath.IsAbs(commonDir) {
		base := dir
		if base == "" {
			base, _ = os.Getwd()
		}
		commonDir = filepath.Join(base, commonDir)
	}
	commonDir = filepath.Clean(commonDir)
	if filepath.Base(commonDir) == ".git" {
		return filepath.Dir(commonDir), nil
	}
	return RepoRoot(ctx, dir)
}

// CurrentBranch returns the current branch name, or "" if detached HEAD.
func CurrentBranch(ctx context.Context, dir string) string {
	out, err := Run(ctx, dir, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return out
}

// HeadCommitMessage returns the full commit message of HEAD.
func HeadCommitMessage(ctx context.Context, dir string) (string, error) {
	return Run(ctx, dir, "log", "-1", "--pretty=format:%B")
}

// ChangeIDFromHead extracts the Change-Id footer from HEAD's commit message.
func ChangeIDFromHead(ctx context.Context, dir string) (string, error) {
	msg, err := HeadCommitMessage(ctx, dir)
	if err != nil {
		return "", err
	}
	id := ExtractChangeIDFromMessage(msg)
	if id == "" {
		return "", apperr.New(
			apperr.KindGit,
			"No Change-Id found in HEAD commit. Please provide a change number or Change-Id explicitly.",
		)
	}
	return id, nil
}

// CommitHasChangeID reports whether commit (default "HEAD") has a Change-Id footer.
func CommitHasChangeID(ctx context.Context, dir, commit string) bool {
	if commit == "" {
		commit = "HEAD"
	}
	msg, err := Run(ctx, dir, "log", "-1", "--format=%B", commit)
	if err != nil {
		return false
	}
	return ExtractChangeIDFromMessage(msg) != ""
}

// HooksDir returns the path to the repository's hooks directory, honoring
// git worktrees (common git dir) and core.hooksPath.
func HooksDir(ctx context.Context, dir string) (string, error) {
	// Respect core.hooksPath if configured.
	if hp, err := Run(ctx, dir, "config", "--get", "core.hooksPath"); err == nil && hp != "" {
		if !filepath.IsAbs(hp) {
			root, rerr := RepoRoot(ctx, dir)
			if rerr == nil {
				return filepath.Join(root, hp), nil
			}
			base := dir
			if base == "" {
				base, _ = os.Getwd()
			}
			return filepath.Join(base, hp), nil
		}
		return filepath.Clean(hp), nil
	}
	out, err := Run(ctx, dir, "rev-parse", "--git-path", "hooks")
	if err != nil {
		return "", apperr.New(apperr.KindGit, "Not in a git repository")
	}
	if !filepath.IsAbs(out) {
		base := dir
		if base == "" {
			base, _ = os.Getwd()
		}
		out = filepath.Join(base, out)
	}
	return filepath.Clean(out), nil
}

// HasCommitMsgHook reports whether an executable commit-msg hook exists.
func HasCommitMsgHook(ctx context.Context, dir string) (bool, error) {
	hooksDir, err := HooksDir(ctx, dir)
	if err != nil {
		return false, err
	}
	hookPath := filepath.Join(hooksDir, "commit-msg")
	info, err := os.Stat(hookPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if runtime.GOOS == "windows" {
		return true, nil
	}
	return info.Mode().Perm()&0o100 != 0, nil
}

// WriteCommitMsgHook writes content to .git/hooks/commit-msg with mode 0755.
func WriteCommitMsgHook(ctx context.Context, dir, content string) (string, error) {
	if !strings.HasPrefix(content, "#!") {
		return "", apperr.New(apperr.KindValidation, "Downloaded hook does not appear to be a valid script")
	}
	hooksDir, err := HooksDir(ctx, dir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(hooksDir, 0o750); err != nil {
		return "", apperr.Wrap(apperr.KindGit, err, "Failed to create hooks directory: %v", err)
	}
	hookPath := filepath.Join(hooksDir, "commit-msg")
	if err := os.WriteFile(hookPath, []byte(content), 0o755); err != nil { //nolint:gosec // git hooks must be executable
		return "", apperr.Wrap(apperr.KindGit, err, "Failed to write commit-msg hook: %v", err)
	}
	return hookPath, nil
}

// AmendWithChangeID runs `git commit --amend --no-edit` and verifies that HEAD
// now contains a Change-Id footer.
func AmendWithChangeID(ctx context.Context, dir string) error {
	if _, err := Run(ctx, dir, "commit", "--amend", "--no-edit"); err != nil {
		return apperr.Wrap(apperr.KindGit, err, "Failed to amend commit: %v", err)
	}
	if !CommitHasChangeID(ctx, dir, "HEAD") {
		return apperr.New(apperr.KindGit, "Failed to add Change-Id to commit. Hook may not be working correctly.")
	}
	return nil
}

// Remotes returns a map of remote name -> URL for direction ("fetch" or "push").
func Remotes(ctx context.Context, dir, direction string) map[string]string {
	out, err := Run(ctx, dir, "remote", "-v")
	if err != nil {
		return nil
	}
	res := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		m := remoteLineRe.FindStringSubmatch(strings.TrimSpace(line))
		if len(m) == 4 && m[3] == direction {
			res[m[1]] = m[2]
		}
	}
	return res
}

// ExtractRemoteHostname extracts the hostname from an SSH or HTTP(S) git remote URL.
func ExtractRemoteHostname(remoteURL string) string {
	if strings.Contains(remoteURL, "://") {
		u, err := url.Parse(remoteURL)
		if err != nil {
			return ""
		}
		return u.Hostname()
	}
	// SCP-style SSH URL: [user@]host:path
	if at := strings.Index(remoteURL, "@"); at >= 0 {
		rest := remoteURL[at+1:]
		if colon := strings.Index(rest, ":"); colon > 0 {
			return rest[:colon]
		}
	}
	return ""
}

// FindMatchingRemote returns the remote name whose hostname matches gerritHost.
func FindMatchingRemote(ctx context.Context, dir, gerritHost, direction string) string {
	u, err := url.Parse(gerritHost)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	target := strings.ToLower(u.Hostname())
	remotes := Remotes(ctx, dir, direction)
	// Prefer "origin" if it matches.
	if rawURL, ok := remotes["origin"]; ok && strings.EqualFold(ExtractRemoteHostname(rawURL), target) {
		return "origin"
	}
	for name, rawURL := range remotes {
		if strings.EqualFold(ExtractRemoteHostname(rawURL), target) {
			return name
		}
	}
	return ""
}

// LocalBranchExists reports whether branchName exists locally.
func LocalBranchExists(ctx context.Context, dir, branchName string) bool {
	if err := ValidateGitSafe(branchName, "branch name"); err != nil {
		return false
	}
	_, err := Run(ctx, dir, "rev-parse", "--verify", "refs/heads/"+branchName)
	return err == nil
}

// RemoteBranchExists reports whether remote/branch exists.
func RemoteBranchExists(ctx context.Context, dir, remote, branch string) bool {
	_, err := Run(ctx, dir, "rev-parse", "--verify", remote+"/"+branch)
	return err == nil
}

// TrackingBranch returns the upstream branch name without the remote prefix.
func TrackingBranch(ctx context.Context, dir string) string {
	upstream, err := Run(ctx, dir, "rev-parse", "--abbrev-ref", "@{upstream}")
	if err != nil || upstream == "" || strings.Contains(upstream, "@{") {
		return ""
	}
	if slash := strings.Index(upstream, "/"); slash >= 0 {
		return upstream[slash+1:]
	}
	return upstream
}

// DetectTargetBranch detects the target Gerrit branch: tracking branch,
// <remote>/main, <remote>/master, or "master".
func DetectTargetBranch(ctx context.Context, dir, remote string) string {
	if tb := TrackingBranch(ctx, dir); tb != "" {
		return tb
	}
	if RemoteBranchExists(ctx, dir, remote, "main") {
		return "main"
	}
	if RemoteBranchExists(ctx, dir, remote, "master") {
		return "master"
	}
	return "master"
}

// DetectRebaseBase detects the upstream ref to rebase onto.
func DetectRebaseBase(ctx context.Context, dir, remote string) string {
	if upstream, err := Run(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD@{u}"); err == nil && upstream != "" && !strings.Contains(upstream, "@{u}") {
		return upstream
	}
	for _, b := range []string{remote + "/main", remote + "/master"} {
		if _, err := Run(ctx, dir, "rev-parse", "--verify", b); err == nil {
			return b
		}
	}
	return remote + "/main"
}

// WorktreeEntry describes a parsed entry from `git worktree list --porcelain`.
type WorktreeEntry struct {
	Path         string `json:"path"`
	Head         string `json:"head"`
	Branch       string `json:"branch,omitempty"`
	IsDetached   bool   `json:"isDetached"`
	IsGerManaged bool   `json:"isGerManaged"`
}

// ParseWorktreeList parses the porcelain output of `git worktree list --porcelain`.
func ParseWorktreeList(out string) []WorktreeEntry {
	var entries []WorktreeEntry
	blocks := strings.Split(strings.TrimSpace(out), "\n\n")
	sep := string(filepath.Separator)
	gerSeg := sep + ".ger" + sep
	for _, block := range blocks {
		if strings.TrimSpace(block) == "" {
			continue
		}
		var e WorktreeEntry
		for _, line := range strings.Split(strings.TrimSpace(block), "\n") {
			switch {
			case strings.HasPrefix(line, "worktree "):
				e.Path = strings.TrimPrefix(line, "worktree ")
			case strings.HasPrefix(line, "HEAD "):
				h := strings.TrimPrefix(line, "HEAD ")
				if len(h) > 7 {
					h = h[:7]
				}
				e.Head = h
			case strings.HasPrefix(line, "branch "):
				e.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
			case line == "detached":
				e.IsDetached = true
			}
		}
		if e.Path == "" {
			continue
		}
		e.IsGerManaged = strings.Contains(e.Path, gerSeg) || strings.Contains(e.Path, "/.ger/")
		entries = append(entries, e)
	}
	return entries
}

func escapePushOption(v string) string {
	// url.PathEscape leaves commas unescaped, which delimit Gerrit push options.
	return strings.ReplaceAll(url.PathEscape(v), ",", "%2C")
}

// BuildPushRefspec constructs the Gerrit push refspec refs/for/<branch>[%opts].
func BuildPushRefspec(branch string, opts PushSpecOptions) string {
	refspec := "refs/for/" + branch
	var params []string
	if opts.Topic != "" {
		params = append(params, "topic="+escapePushOption(opts.Topic))
	}
	if opts.WIP || opts.Draft {
		params = append(params, "wip")
	}
	if opts.Ready {
		params = append(params, "ready")
	}
	if opts.Private {
		params = append(params, "private")
	}
	for _, r := range opts.Reviewers {
		params = append(params, "r="+r)
	}
	for _, c := range opts.CCs {
		params = append(params, "cc="+c)
	}
	for _, tag := range opts.Hashtags {
		params = append(params, "hashtag="+escapePushOption(tag))
	}
	if len(params) > 0 {
		refspec += "%" + strings.Join(params, ",")
	}
	return refspec
}

// PushSpecOptions holds Gerrit push refspec parameters.
type PushSpecOptions struct {
	Topic     string
	Reviewers []string
	CCs       []string
	Hashtags  []string
	WIP       bool
	Ready     bool
	Private   bool
	Draft     bool
}

var pushURLRe = regexp.MustCompile(`remote:\s+(https?://\S+/c/\S+/\+/\d+)`)

// ExtractPushChangeURL parses the Gerrit change URL from `git push` output.
func ExtractPushChangeURL(output string) string {
	m := pushURLRe.FindStringSubmatch(output)
	if len(m) > 1 {
		return m[1]
	}
	return ""
}

// ValidateEmails validates basic email formatting for reviewer/cc push options.
func ValidateEmails(emails []string, field string) error {
	for _, e := range emails {
		at := strings.Index(e, "@")
		if at <= 0 || strings.ContainsAny(e, " \t\r\n,%") {
			return apperr.New(apperr.KindValidation, "Invalid email address for %s: %q\nExpected format: user@domain.com", field, e)
		}
		domain := e[at+1:]
		if !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
			return apperr.New(apperr.KindValidation, "Invalid email address for %s: %q\nExpected format: user@domain.com", field, e)
		}
	}
	return nil
}

// OpenURLCommand returns the OS command and args to open a URL in the default browser.
func OpenURLCommand(rawURL string) (string, []string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return "", nil, apperr.New(apperr.KindValidation, "Invalid URL format: only valid https:// URLs are allowed")
	}
	if strings.ContainsAny(rawURL, ";&|`$(){}[]\\'\"<>") {
		return "", nil, apperr.New(apperr.KindValidation, "URL contains potentially dangerous characters")
	}
	switch runtime.GOOS {
	case "darwin":
		return "open", []string{u.String()}, nil
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", u.String()}, nil
	default:
		return "xdg-open", []string{u.String()}, nil
	}
}

// FormatCommand is a helper for displaying git commands in diagnostics.
func FormatCommand(args []string) string {
	return fmt.Sprintf("git %s", strings.Join(args, " "))
}
