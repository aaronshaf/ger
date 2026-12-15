package cli

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aaronshaf/ger/internal/fakegerrit"
)

const covGTChangeIDFooter = "Change-Id: I7a1f0c2d9e8b7a6f5e4d3c2b1a09f8e7d6c5b4a3"

// covGTRepo clones a local bare remote; file://127.0.0.1 keeps the fake Gerrit hostname.
type covGTRepo struct {
	t       *testing.T
	srv     *fakegerrit.Server
	seed    string
	bare    string
	clone   string
	base    string // commit on main
	psTwo   string // refs/changes/45/12345/2
	psThree string // refs/changes/45/12345/3
}

func covGTEnv(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("tests build file:// remote URLs from POSIX paths")
	}
	t.Setenv("GIT_AUTHOR_NAME", "Alice")
	t.Setenv("GIT_AUTHOR_EMAIL", "alice@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Alice")
	t.Setenv("GIT_COMMITTER_EMAIL", "alice@example.com")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func covGTGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func covGTCommit(t *testing.T, dir, file, content, msg string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	covGTGit(t, dir, "add", file)
	covGTGit(t, dir, "commit", "-q", "-m", msg)
	return covGTGit(t, dir, "rev-parse", "HEAD")
}

func covGTNewRepo(t *testing.T, publishChanges bool) *covGTRepo {
	t.Helper()
	covGTEnv(t)
	srv, _ := setupTestServer(t)

	root := t.TempDir()
	r := &covGTRepo{
		t:     t,
		srv:   srv,
		seed:  filepath.Join(root, "seed"),
		bare:  filepath.Join(root, "remote", "demo-repo"),
		clone: filepath.Join(root, "clone"),
	}
	covGTGit(t, root, "init", "-q", "--bare", "-b", "main", r.bare)
	covGTGit(t, root, "init", "-q", "-b", "main", r.seed)
	r.base = covGTCommit(t, r.seed, "README.md", "hello\n", "chore: add readme")
	covGTGit(t, r.seed, "push", "-q", r.bare, "HEAD:refs/heads/main")
	r.psTwo = covGTCommit(t, r.seed, "b.txt", "patchset two\n", "feat: add widget caching")
	r.psThree = covGTCommit(t, r.seed, "c.txt", "patchset three\n", "feat: add widget caching")
	if publishChanges {
		covGTGit(t, r.seed, "push", "-q", r.bare,
			r.psTwo+":refs/changes/45/12345/2",
			r.psThree+":refs/changes/45/12345/3")
	}

	covGTGit(t, root, "clone", "-q", r.bare, r.clone)
	r.setOrigin(covGTRemoteURL(r.bare))
	covGTGit(t, r.clone, "config", "commit.gpgsign", "false")
	return r
}

func covGTRemoteURL(bare string) string {
	return "file://127.0.0.1" + bare
}

func (r *covGTRepo) git(args ...string) string {
	return covGTGit(r.t, r.clone, args...)
}

func (r *covGTRepo) head() string {
	return r.git("rev-parse", "HEAD")
}

func (r *covGTRepo) worktree() string {
	return filepath.Join(r.clone, ".ger", "12345")
}

func (r *covGTRepo) setOrigin(url string) {
	r.git("remote", "set-url", "origin", url)
}

func (r *covGTRepo) commit(file, msg string) string {
	return covGTCommit(r.t, r.clone, file, file+" content\n", msg)
}

// pushConflictingMain adds c.txt on main so patchset three conflicts.
func (r *covGTRepo) pushConflictingMain() {
	covGTGit(r.t, r.seed, "checkout", "-q", "-b", "conflict", r.base)
	covGTCommit(r.t, r.seed, "c.txt", "conflicting\n", "feat: conflicting c.txt")
	covGTGit(r.t, r.seed, "push", "-q", r.bare, "HEAD:refs/heads/main")
}

func covGTSetupWorktree(t *testing.T, r *covGTRepo, change string) {
	t.Helper()
	runCLI(t, r.clone, "", "tree", "setup", change).wantCode(t, 0)
}

func covGTAssertGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("%s still exists (stat err: %v)", path, err)
	}
}

func covGTAssertHead(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("HEAD = %s, want %s", got, want)
	}
}

func TestCovGTTreeSetupPretty(t *testing.T) {
	r := covGTNewRepo(t, true)

	res := runCLI(t, r.clone, "", "tree", "setup", "12345")
	res.wantCode(t, 0)
	res.wantOut(t, "Setting up worktree for change 12345", "feat: add widget caching", "Worktree ready", filepath.Join(".ger", "12345"))
	covGTAssertHead(t, covGTGit(t, r.worktree(), "rev-parse", "HEAD"), r.psThree)

	again := runCLI(t, r.clone, "", "tree", "setup", "12345")
	again.wantCode(t, 0)
	again.wantOut(t, "Worktree already exists")
}

func TestCovGTTreeSetupJSONAndXML(t *testing.T) {
	t.Run("json", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "tree", "setup", "12345", "--json")
		res.wantCode(t, 0)
		res.wantOut(t, `"status": "success"`, `"change_number": 12345`, `"created": true`, `"subject": "feat: add widget caching"`)
		res.noOut(t, "Setting up worktree")

		again := runCLI(t, r.clone, "", "tree", "setup", "12345", "--json")
		again.wantCode(t, 0)
		again.wantOut(t, `"exists": true`)
	})
	t.Run("xml", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "tree", "setup", "12345", "--xml")
		res.wantCode(t, 0)
		res.wantOut(t, "<tree_setup>", "<change_number>12345</change_number>", "<created>true</created>")

		again := runCLI(t, r.clone, "", "tree", "setup", "12345", "--xml")
		again.wantCode(t, 0)
		again.wantOut(t, "<exists>true</exists>")
	})
}

func TestCovGTTreeSetupPatchsetAndFailures(t *testing.T) {
	t.Run("patchset selects revision", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "tree", "setup", "12345/2").wantCode(t, 0)
		covGTAssertHead(t, covGTGit(t, r.worktree(), "rev-parse", "HEAD"), r.psTwo)
	})
	t.Run("json and xml together", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "tree", "setup", "12345", "--json", "--xml").wantCode(t, 64)
	})
	t.Run("unknown change", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "tree", "setup", "99999").wantCode(t, 5)
	})
	t.Run("outside repo", func(t *testing.T) {
		setupTestServer(t)
		res := runCLI(t, t.TempDir(), "", "tree", "setup", "12345")
		res.wantCode(t, 1)
		res.wantErr(t, "Not in a git repository")
	})
	t.Run("no matching remote", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		r.setOrigin(r.bare)
		res := runCLI(t, r.clone, "", "tree", "setup", "12345")
		res.wantCode(t, 1)
		res.wantErr(t, "No git remote found matching Gerrit host")
	})
	t.Run("change ref missing on remote", func(t *testing.T) {
		r := covGTNewRepo(t, false)
		res := runCLI(t, r.clone, "", "tree", "setup", "12345")
		res.wantCode(t, 1)
		res.wantErr(t, "Failed to fetch change")
	})
	t.Run(".ger is a file", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		if err := os.WriteFile(filepath.Join(r.clone, ".ger"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		res := runCLI(t, r.clone, "", "tree", "setup", "12345")
		res.wantCode(t, 1)
		res.wantErr(t, "Failed to create .ger directory")
	})
}

func TestCovGTWorkspaceDeprecated(t *testing.T) {
	t.Run("pretty warns and reuses worktree", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "workspace", "12345")
		res.wantCode(t, 0)
		res.wantErr(t, `"ger workspace" is deprecated`)
		res.wantOut(t, "Workspace created successfully!", filepath.Join(".ger", "12345"))

		again := runCLI(t, r.clone, "", "workspace", "12345")
		again.wantCode(t, 0)
		again.wantErr(t, "deprecated")
		again.wantOut(t, "Workspace already exists at")
	})
	t.Run("json omits deprecation note", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "workspace", "12345", "--json")
		res.wantCode(t, 0)
		res.wantOut(t, `"created": true`)
		if strings.Contains(res.stderr, "deprecated") {
			t.Errorf("stderr should omit deprecation note in JSON mode:\n%s", res.stderr)
		}
	})
	t.Run("xml", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "workspace", "12345", "--xml")
		res.wantCode(t, 0)
		res.wantOut(t, "<workspace>", "<created>true</created>")
		if strings.Contains(res.stderr, "deprecated") {
			t.Errorf("stderr should omit deprecation note in XML mode:\n%s", res.stderr)
		}

		again := runCLI(t, r.clone, "", "workspace", "12345", "--xml")
		again.wantCode(t, 0)
		again.wantOut(t, "<exists>true</exists>")
	})
}

func TestCovGTTreesListing(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "trees").wantOut(t, "No ger-managed worktrees found", "ger tree setup")
		runCLI(t, r.clone, "", "trees", "--json").wantOut(t, `"worktrees": []`)

		xml := runCLI(t, r.clone, "", "trees", "--xml")
		xml.wantCode(t, 0)
		xml.wantOut(t, "<worktrees>", "</worktrees>")
		xml.noOut(t, "<worktree>")
	})
	t.Run("lists ger worktree", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")

		pretty := runCLI(t, r.clone, "", "trees")
		pretty.wantCode(t, 0)
		pretty.wantOut(t, "Worktrees:", filepath.Join(".ger", "12345"), "detached HEAD")

		runCLI(t, r.clone, "", "trees", "--json").wantOut(t, `"isGerManaged": true`)

		xml := runCLI(t, r.clone, "", "trees", "--xml")
		xml.wantCode(t, 0)
		xml.wantOut(t, "<ger_managed>true</ger_managed>", "<detached>true</detached>")
	})
	t.Run("all includes main checkout", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")

		runCLI(t, r.clone, "", "trees", "--all", "--json").wantOut(t, `"isGerManaged": false`, `"isGerManaged": true`)
		runCLI(t, r.clone, "", "trees", "--all", "--xml").wantOut(t, "<ger_managed>false</ger_managed>")
		runCLI(t, r.clone, "", "trees", "--all").wantOut(t, "Worktrees:", filepath.Base(r.clone))
	})
	t.Run("json and xml together", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "trees", "--json", "--xml").wantCode(t, 64)
	})
	t.Run("outside repo", func(t *testing.T) {
		setupTestServer(t)
		res := runCLI(t, t.TempDir(), "", "trees")
		res.wantCode(t, 1)
		res.wantErr(t, "Not in a git repository")
	})
}

func TestCovGTTreeCleanup(t *testing.T) {
	t.Run("nothing to clean", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "tree", "cleanup").wantOut(t, "No ger-managed worktrees to clean up")
		runCLI(t, r.clone, "", "tree", "cleanup", "--json").wantOut(t, `"removed": []`)

		xml := runCLI(t, r.clone, "", "tree", "cleanup", "--xml")
		xml.wantCode(t, 0)
		xml.wantOut(t, "<tree_cleanup>", "<removed></removed>")
	})
	t.Run("specific pretty", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		res := runCLI(t, r.clone, "", "tree", "cleanup", "12345")
		res.wantCode(t, 0)
		res.wantOut(t, "Removed 1 worktree")
		covGTAssertGone(t, r.worktree())
	})
	t.Run("specific json", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		res := runCLI(t, r.clone, "", "tree", "cleanup", "12345", "--json")
		res.wantCode(t, 0)
		res.wantOut(t, `"status": "success"`, `"failed": []`, filepath.Join(".ger", "12345"))
		covGTAssertGone(t, r.worktree())
	})
	t.Run("specific xml", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		res := runCLI(t, r.clone, "", "tree", "cleanup", "12345", "--xml")
		res.wantCode(t, 0)
		res.wantOut(t, "<tree_cleanup>", "<removed>", filepath.Join(".ger", "12345"))
		covGTAssertGone(t, r.worktree())
	})
	t.Run("invalid change id", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "tree", "cleanup", "abc")
		res.wantCode(t, 64)
		res.wantErr(t, "Invalid change ID: abc")
	})
	t.Run("unknown change id", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "tree", "cleanup", "99999")
		res.wantCode(t, 5)
		res.wantErr(t, "No worktree found for change 99999")
	})
	t.Run("dirty worktree needs force", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		if err := os.WriteFile(filepath.Join(r.worktree(), "b.txt"), []byte("local edit\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		res := runCLI(t, r.clone, "", "tree", "cleanup", "12345")
		res.wantCode(t, 0)
		res.wantOut(t, "Could not remove", "No worktrees were removed")
		if _, err := os.Stat(r.worktree()); err != nil {
			t.Fatalf("dirty worktree should remain: %v", err)
		}

		forced := runCLI(t, r.clone, "", "tree", "cleanup", "12345", "--force")
		forced.wantCode(t, 0)
		forced.wantOut(t, "Removed 1 worktree")
		covGTAssertGone(t, r.worktree())
	})
	t.Run("dirty worktree json reports failed", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		if err := os.WriteFile(filepath.Join(r.worktree(), "b.txt"), []byte("local edit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		res := runCLI(t, r.clone, "", "tree", "cleanup", "--json")
		res.wantCode(t, 0)
		res.wantOut(t, `"removed": []`, filepath.Join(".ger", "12345"))
	})
	t.Run("dirty worktree xml reports failed", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		if err := os.WriteFile(filepath.Join(r.worktree(), "b.txt"), []byte("local edit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		res := runCLI(t, r.clone, "", "tree", "cleanup", "--xml")
		res.wantCode(t, 0)
		res.wantOut(t, "<failed>", filepath.Join(".ger", "12345"))
	})
	t.Run("all pretty", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		res := runCLI(t, r.clone, "", "tree", "cleanup")
		res.wantCode(t, 0)
		res.wantOut(t, "Removed 1 worktree")
		covGTAssertGone(t, r.worktree())
	})
	t.Run("all json", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		res := runCLI(t, r.clone, "", "tree", "cleanup", "--json")
		res.wantCode(t, 0)
		res.wantOut(t, `"status": "success"`, filepath.Join(".ger", "12345"))
		covGTAssertGone(t, r.worktree())
	})
	t.Run("all xml", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		res := runCLI(t, r.clone, "", "tree", "cleanup", "--xml")
		res.wantCode(t, 0)
		res.wantOut(t, "<tree_cleanup>", "</tree_cleanup>", filepath.Join(".ger", "12345"))
		covGTAssertGone(t, r.worktree())
	})
	t.Run("json and xml together", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "tree", "cleanup", "--json", "--xml").wantCode(t, 64)
	})
	t.Run("outside repo", func(t *testing.T) {
		setupTestServer(t)
		res := runCLI(t, t.TempDir(), "", "tree", "cleanup")
		res.wantCode(t, 1)
		res.wantErr(t, "Not in a git repository")
	})
}

func TestCovGTTreeRebase(t *testing.T) {
	t.Run("outside ger worktree", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "tree", "rebase")
		res.wantCode(t, 1)
		res.wantErr(t, "Not inside a ger-managed worktree")
	})
	t.Run("pretty", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		res := runCLI(t, r.worktree(), "", "tree", "rebase")
		res.wantCode(t, 0)
		res.wantOut(t, "Rebasing onto origin/main", "Rebase complete")
	})
	t.Run("json", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		res := runCLI(t, r.worktree(), "", "tree", "rebase", "--json")
		res.wantCode(t, 0)
		res.wantOut(t, `"status": "success"`, `"base": "origin/main"`)
	})
	t.Run("xml", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		res := runCLI(t, r.worktree(), "", "tree", "rebase", "--xml")
		res.wantCode(t, 0)
		res.wantOut(t, "<tree_rebase>", "<status>success</status>", "origin/main")
	})
	t.Run("onto flag", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		res := runCLI(t, r.worktree(), "", "tree", "rebase", "--onto", "origin/main")
		res.wantCode(t, 0)
		res.wantOut(t, "Rebasing onto origin/main")
	})
	t.Run("conflict fails with guidance", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		r.pushConflictingMain()
		res := runCLI(t, r.worktree(), "", "tree", "rebase")
		res.wantCode(t, 1)
		res.wantErr(t, "Rebase failed", "git rebase --abort")
	})
}

func TestCovGTInstallHook(t *testing.T) {
	t.Run("pretty install skip and force", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		hook := filepath.Join(r.clone, ".git", "hooks", "commit-msg")

		res := runCLI(t, r.clone, "", "install-hook")
		res.wantCode(t, 0)
		res.wantOut(t, "Installing commit-msg hook from "+r.srv.URL, "commit-msg hook installed successfully")
		info, err := os.Stat(hook)
		if err != nil {
			t.Fatalf("hook not written: %v", err)
		}
		if info.Mode().Perm()&0o100 == 0 {
			t.Errorf("hook is not executable: %v", info.Mode())
		}

		skip := runCLI(t, r.clone, "", "install-hook")
		skip.wantCode(t, 0)
		skip.wantOut(t, "commit-msg hook already installed", "Use --force to overwrite")

		force := runCLI(t, r.clone, "", "install-hook", "--force")
		force.wantCode(t, 0)
		force.wantOut(t, "Overwriting existing commit-msg hook...", "commit-msg hook installed successfully")
	})
	t.Run("xml", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "install-hook", "--xml")
		res.wantCode(t, 0)
		res.wantOut(t, "<install_hook_result>", "<status>success</status>")

		skip := runCLI(t, r.clone, "", "install-hook", "--xml")
		skip.wantCode(t, 0)
		skip.wantOut(t, "<status>skipped</status>", "Use --force to overwrite")
	})
	t.Run("json", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "install-hook", "--json")
		res.wantCode(t, 0)
		res.wantOut(t, `"status": "success"`)

		skip := runCLI(t, r.clone, "", "install-hook", "--json")
		skip.wantCode(t, 0)
		skip.wantOut(t, `"status": "skipped"`, `"hint": "Use --force to overwrite"`)
	})
	t.Run("download failure", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		r.srv.StatusHooks["commit-msg"] = http.StatusInternalServerError
		res := runCLI(t, r.clone, "", "install-hook")
		res.wantCode(t, 4)
		res.wantErr(t, "Failed to download commit-msg hook")
	})
	t.Run("outside repo", func(t *testing.T) {
		setupTestServer(t)
		res := runCLI(t, t.TempDir(), "", "install-hook")
		res.wantCode(t, 1)
		res.wantErr(t, "Not in a git repository")
	})
}

func TestCovGTPushDryRun(t *testing.T) {
	t.Run("with Change-Id and all options", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		head := r.commit("d.txt", "feat: dry run\n\n"+covGTChangeIDFooter)

		res := runCLI(t, r.clone, "", "push", "--dry-run",
			"--topic", "widgets",
			"--reviewer", "alice@example.com",
			"--cc", "bob@example.com",
			"--wip", "--ready",
			"--hashtag", "perf",
			"--private",
			"--branch", "main")
		res.wantCode(t, 0)
		res.wantOut(t,
			"Dry run mode - no changes will be pushed",
			"Branch: main -> main",
			"Topic: widgets",
			"Reviewers: alice@example.com",
			"CC: bob@example.com",
			"Work-in-Progress",
			"Ready for Review",
			"Hashtags: perf",
			"Push successful!")

		if refs := covGTGit(t, r.bare, "for-each-ref", "--format=%(refname)"); strings.Contains(refs, "refs/for/") {
			t.Errorf("dry run created a Gerrit ref:\n%s", refs)
		}
		covGTAssertHead(t, r.head(), head)
	})
	t.Run("missing Change-Id does not mutate", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		head := r.commit("e.txt", "feat: no id")

		res := runCLI(t, r.clone, "", "push", "--dry-run")
		res.wantCode(t, 0)
		res.wantOut(t, "HEAD commit is missing Change-Id", "Push successful!")
		covGTAssertHead(t, r.head(), head)
		if _, err := os.Stat(filepath.Join(r.clone, ".git", "hooks", "commit-msg")); err == nil {
			t.Error("dry run installed the commit-msg hook")
		}
		if msg := r.git("log", "-1", "--format=%B"); strings.Contains(msg, "Change-Id:") {
			t.Errorf("dry run added a Change-Id:\n%s", msg)
		}
	})
}

func TestCovGTPushInstallsHookAndAddsChangeID(t *testing.T) {
	r := covGTNewRepo(t, true)
	r.commit("f.txt", "feat: push me")

	res := runCLI(t, r.clone, "", "push")
	res.wantCode(t, 0)
	res.wantOut(t,
		"commit-msg hook installed successfully",
		"Amending commit to add Change-Id...",
		"Change-Id added to commit",
		"Push successful!")

	if msg := r.git("log", "-1", "--format=%B"); !strings.Contains(msg, "Change-Id: I") {
		t.Errorf("HEAD message lacks Change-Id:\n%s", msg)
	}
	if pushed := covGTGit(t, r.bare, "rev-parse", "refs/for/main"); pushed != r.head() {
		t.Errorf("refs/for/main = %s, want HEAD %s", pushed, r.head())
	}
}

func TestCovGTPushRejectsMissingChangeIDWhenHookInstalled(t *testing.T) {
	r := covGTNewRepo(t, true)
	head := r.commit("g.txt", "feat: no id")
	runCLI(t, r.clone, "", "install-hook").wantCode(t, 0)

	res := runCLI(t, r.clone, "", "push")
	res.wantCode(t, 1)
	res.wantErr(t, "Commit is missing Change-Id", "git commit --amend")
	covGTAssertHead(t, r.head(), head)
}

func TestCovGTPushValidation(t *testing.T) {
	t.Run("invalid reviewer", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "push", "--reviewer", "not-an-email")
		res.wantCode(t, 64)
		res.wantErr(t, "Invalid email address for reviewer")
	})
	t.Run("invalid cc", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "push", "--cc", "nobody@localhost")
		res.wantCode(t, 64)
		res.wantErr(t, "Invalid email address for cc")
	})
	t.Run("outside repo", func(t *testing.T) {
		setupTestServer(t)
		res := runCLI(t, t.TempDir(), "", "push")
		res.wantCode(t, 1)
		res.wantErr(t, "Not in a git repository")
	})
	t.Run("no matching remote", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		r.commit("h.txt", "feat: h\n\n"+covGTChangeIDFooter)
		r.setOrigin(r.bare)
		res := runCLI(t, r.clone, "", "push")
		res.wantCode(t, 1)
		res.wantErr(t, "No git remote found matching Gerrit host")
	})
	t.Run("invalid branch", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		r.commit("i.txt", "feat: i\n\n"+covGTChangeIDFooter)
		res := runCLI(t, r.clone, "", "push", "--branch=-evil")
		res.wantCode(t, 64)
	})
}

func TestCovGTCheckout(t *testing.T) {
	t.Run("creates review branch", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "checkout", "12345")
		res.wantCode(t, 0)
		res.wantOut(t, "Created and checked out review/12345", "Tracking origin/main", "/c/demo-repo/+/12345")
		if branch := r.git("rev-parse", "--abbrev-ref", "HEAD"); branch != "review/12345" {
			t.Errorf("branch = %s, want review/12345", branch)
		}
		covGTAssertHead(t, r.head(), r.psThree)
	})
	t.Run("rerun from another branch updates existing branch", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "checkout", "12345").wantCode(t, 0)
		r.git("checkout", "-q", "main")

		res := runCLI(t, r.clone, "", "checkout", "12345")
		res.wantCode(t, 0)
		res.wantOut(t, "Updated and checked out review/12345")
		covGTAssertHead(t, r.head(), r.psThree)
	})
	t.Run("rerun from review branch updates existing branch", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "checkout", "12345").wantCode(t, 0)

		res := runCLI(t, r.clone, "", "checkout", "12345")
		res.wantCode(t, 0)
		res.wantOut(t, "Updated and checked out review/12345")
	})
	t.Run("patchset detached", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "checkout", "12345/2", "--detach")
		res.wantCode(t, 0)
		res.wantOut(t, "Checked out in detached HEAD mode")
		covGTAssertHead(t, r.head(), r.psTwo)
	})
	t.Run("explicit remote", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "checkout", "12345", "--remote", "origin")
		res.wantCode(t, 0)
		res.wantOut(t, "Created and checked out review/12345")
	})
	t.Run("missing upstream ref", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		r.git("update-ref", "-d", "refs/remotes/origin/main")
		res := runCLI(t, r.clone, "", "checkout", "12345")
		res.wantCode(t, 0)
		res.wantOut(t, "Could not set upstream tracking to origin/main")
	})
	t.Run("unknown remote", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "checkout", "12345", "--remote", "nope")
		res.wantCode(t, 1)
		res.wantErr(t, "Failed to fetch change from remote")
	})
	t.Run("outside repo", func(t *testing.T) {
		setupTestServer(t)
		res := runCLI(t, t.TempDir(), "", "checkout", "12345")
		res.wantCode(t, 1)
		res.wantErr(t, "Not in a git repository")
	})
}

func TestCovGTCherry(t *testing.T) {
	t.Run("picks current patchset", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "cherry", "12345")
		res.wantCode(t, 0)
		res.wantOut(t, "Cherry-picked change 12345 successfully")
		if _, err := os.Stat(filepath.Join(r.clone, "c.txt")); err != nil {
			t.Errorf("c.txt not applied: %v", err)
		}
	})
	t.Run("no-commit stages changes", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "cherry", "12345/2", "--no-commit")
		res.wantCode(t, 0)
		res.wantOut(t, "Changes staged (not committed)")
		if staged := r.git("diff", "--cached", "--name-only"); !strings.Contains(staged, "b.txt") {
			t.Errorf("staged files = %q, want b.txt", staged)
		}
	})
	t.Run("no-verify bypasses commit hooks", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		// Install a failing commit-msg hook to prove --no-verify actually bypasses hooks.
		hookPath := filepath.Join(r.clone, ".git", "hooks", "commit-msg")
		if err := os.WriteFile(hookPath, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		res := runCLI(t, r.clone, "", "cherry", "12345/2", "--no-verify")
		res.wantCode(t, 0)
		res.wantOut(t, "core.hooksPath=", "Cherry-picked change 12345 successfully")
	})
	t.Run("conflict fails", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		r.git("checkout", "-q", "-b", "local-c", "main")
		r.commit("c.txt", "feat: local c.txt")
		res := runCLI(t, r.clone, "", "cherry", "12345")
		res.wantCode(t, 1)
		res.wantErr(t, "Cherry-pick failed")
	})
	t.Run("unknown remote", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		res := runCLI(t, r.clone, "", "cherry", "12345", "--remote", "nope")
		res.wantCode(t, 1)
		res.wantErr(t, "Failed to fetch")
	})
	t.Run("outside repo", func(t *testing.T) {
		setupTestServer(t)
		res := runCLI(t, t.TempDir(), "", "cherry", "12345")
		res.wantCode(t, 1)
		res.wantErr(t, "Not in a git repository")
	})
}

func TestCovGTOpen(t *testing.T) {
	t.Run("rejects non-https change URL", func(t *testing.T) {
		setupTestServer(t)
		res := runCLI(t, t.TempDir(), "", "open", "12345")
		res.wantCode(t, 64)
		res.wantErr(t, "only valid https:// URLs are allowed")
	})
	t.Run("unknown change", func(t *testing.T) {
		setupTestServer(t)
		runCLI(t, t.TempDir(), "", "open", "99999").wantCode(t, 5)
	})
	t.Run("no argument outside repo", func(t *testing.T) {
		setupTestServer(t)
		runCLI(t, t.TempDir(), "", "open").wantCode(t, 1)
	})
}

// setPreReceive writes a bare-remote pre-receive hook whose stderr reaches the client as "remote:" lines.
func (r *covGTRepo) setPreReceive(script string) {
	r.t.Helper()
	path := filepath.Join(r.bare, "hooks", "pre-receive")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		r.t.Fatal(err)
	}
}

// chmodHooks changes the clone's hooks directory mode and restores it on cleanup.
func (r *covGTRepo) chmodHooks(mode os.FileMode) {
	r.t.Helper()
	dir := filepath.Join(r.clone, ".git", "hooks")
	if err := os.Chmod(dir, mode); err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
}

func covGTSkipIfRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("permission checks do not apply to root")
	}
}

func covGTDropConfig(t *testing.T) {
	t.Helper()
	if err := os.Remove(filepath.Join(os.Getenv("HOME"), ".ger", "config.json")); err != nil {
		t.Fatal(err)
	}
}

func TestCovGTMissingConfig(t *testing.T) {
	r := covGTNewRepo(t, true)
	r.commit("j.txt", "feat: j\n\n"+covGTChangeIDFooter)
	covGTDropConfig(t)

	runCLI(t, r.clone, "", "install-hook").wantCode(t, 2)
	runCLI(t, r.clone, "", "push").wantCode(t, 2)
	runCLI(t, r.clone, "", "checkout", "12345").wantCode(t, 2)
	runCLI(t, r.clone, "", "cherry", "12345").wantCode(t, 2)
	runCLI(t, r.clone, "", "tree", "setup", "12345").wantCode(t, 2)
	runCLI(t, r.clone, "", "tree", "rebase").wantCode(t, 2)
	runCLI(t, r.clone, "", "open", "12345").wantCode(t, 2)
}

func TestCovGTTreeSetupMissingPatchset(t *testing.T) {
	r := covGTNewRepo(t, true)
	runCLI(t, r.clone, "", "tree", "setup", "12345/9").wantCode(t, 5)
}

func TestCovGTInstallHookWriteFailure(t *testing.T) {
	covGTSkipIfRoot(t)
	r := covGTNewRepo(t, true)
	r.chmodHooks(0o500)

	res := runCLI(t, r.clone, "", "install-hook")
	res.wantCode(t, 1)
	res.wantErr(t, "Failed to write commit-msg hook")
}

func TestCovGTPushHookFailures(t *testing.T) {
	t.Run("hooks directory unreadable", func(t *testing.T) {
		covGTSkipIfRoot(t)
		r := covGTNewRepo(t, true)
		r.commit("k.txt", "feat: k")
		r.chmodHooks(0o000)
		res := runCLI(t, r.clone, "", "push")
		if res.code == 0 {
			t.Fatalf("push succeeded with unreadable hooks dir:\n%s", res.stdout)
		}
		res.wantErr(t, "permission denied")
	})
	t.Run("hook download fails", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		r.commit("k.txt", "feat: k")
		r.srv.StatusHooks["commit-msg"] = http.StatusInternalServerError
		res := runCLI(t, r.clone, "", "push")
		res.wantCode(t, 4)
		res.wantErr(t, "Failed to download commit-msg hook")
	})
	t.Run("hook write fails", func(t *testing.T) {
		covGTSkipIfRoot(t)
		r := covGTNewRepo(t, true)
		r.commit("k.txt", "feat: k")
		r.chmodHooks(0o500)
		runCLI(t, r.clone, "", "push").wantCode(t, 1)
	})
	t.Run("hook does not add Change-Id", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		r.srv.CommitMsgHook = "#!/bin/sh\nexit 0\n"
		parentBefore := r.head()
		r.commit("k.txt", "feat: k")
		res := runCLI(t, r.clone, "", "push")
		res.wantCode(t, 1)
		res.wantErr(t, "Failed to add Change-Id to commit")
		if gotParent := covGTGit(t, r.clone, "rev-parse", "HEAD^"); gotParent != parentBefore {
			t.Errorf("HEAD^ = %s, want %s", gotParent, parentBefore)
		}
		if msg := covGTGit(t, r.clone, "log", "-1", "--format=%B"); strings.Contains(msg, "Change-Id:") {
			t.Errorf("expected HEAD to remain without Change-Id, got %q", msg)
		}
	})
}

func TestCovGTPushRemoteResponses(t *testing.T) {
	t.Run("success prints change URL and Gerrit response", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		r.commit("l.txt", "feat: l\n\n"+covGTChangeIDFooter)
		r.setPreReceive(`echo "remote: https://gerrit.example.test/c/demo-repo/+/12345" >&2
echo "remote: Ready for review" >&2`)
		res := runCLI(t, r.clone, "", "push")
		res.wantCode(t, 0)
		res.wantOut(t, "Push successful!", "https://gerrit.example.test/c/demo-repo/+/12345", "Gerrit response:", "Ready for review")
	})
	t.Run("no new changes is not an error", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		r.commit("m.txt", "feat: m\n\n"+covGTChangeIDFooter)
		r.setPreReceive(`echo "no new changes" >&2
exit 1`)
		res := runCLI(t, r.clone, "", "push")
		res.wantCode(t, 0)
		res.wantOut(t, "No new changes to push")
	})
	t.Run("authentication failure", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		r.commit("n.txt", "feat: n\n\n"+covGTChangeIDFooter)
		r.setPreReceive(`echo "authentication failed" >&2
exit 1`)
		res := runCLI(t, r.clone, "", "push")
		res.wantCode(t, 3)
		res.wantErr(t, "Authentication failed")
	})
	t.Run("rejected by Gerrit", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		r.commit("o.txt", "feat: o\n\n"+covGTChangeIDFooter)
		r.setPreReceive(`echo "prohibited by Gerrit: branch is closed" >&2
exit 1`)
		res := runCLI(t, r.clone, "", "push")
		res.wantCode(t, 1)
		res.wantErr(t, "Push rejected by Gerrit")
	})
	t.Run("generic rejection", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		r.commit("p.txt", "feat: p\n\n"+covGTChangeIDFooter)
		r.setPreReceive(`echo "something unexpected" >&2
exit 1`)
		res := runCLI(t, r.clone, "", "push")
		res.wantCode(t, 1)
		res.wantErr(t, "Push failed")
	})
}

func TestCovGTPushDetachedHead(t *testing.T) {
	r := covGTNewRepo(t, true)
	r.commit("q.txt", "feat: q\n\n"+covGTChangeIDFooter)
	r.git("checkout", "-q", "--detach")

	res := runCLI(t, r.clone, "", "push", "--dry-run")
	res.wantCode(t, 0)
	res.wantOut(t, "Branch: HEAD -> main")
}

func TestCovGTPushNoRemoteFallbackAndInvalidRemote(t *testing.T) {
	t.Run("checkout remote flag validated", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "checkout", "12345", "--remote=-evil").wantCode(t, 64)
	})
	t.Run("checkout unknown change", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "checkout", "99999").wantCode(t, 5)
	})
	t.Run("checkout unknown patchset", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "checkout", "12345/9").wantCode(t, 5)
	})
	t.Run("checkout blocked by untracked file on branch switch", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupCheckout(t, r)
		r.git("checkout", "-q", "main")
		if err := os.WriteFile(filepath.Join(r.clone, "c.txt"), []byte("local\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		res := runCLI(t, r.clone, "", "checkout", "12345")
		res.wantCode(t, 1)
		res.wantErr(t, "Failed to switch to branch")
	})
	t.Run("checkout blocked by untracked file on branch create", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		if err := os.WriteFile(filepath.Join(r.clone, "c.txt"), []byte("local\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		res := runCLI(t, r.clone, "", "checkout", "12345")
		res.wantCode(t, 1)
		res.wantErr(t, "Failed to create branch")
	})
	t.Run("cherry remote flag validated", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "cherry", "12345", "--remote=-evil").wantCode(t, 64)
	})
	t.Run("cherry unknown change", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "cherry", "99999").wantCode(t, 5)
	})
	t.Run("cherry unknown patchset", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "cherry", "12345/9").wantCode(t, 5)
	})
	t.Run("cherry falls back to origin without matching remote", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		r.setOrigin(r.bare)
		res := runCLI(t, r.clone, "", "cherry", "12345")
		res.wantCode(t, 0)
		res.wantOut(t, "Cherry-picked change 12345 successfully")
	})
}

func covGTSetupCheckout(t *testing.T, r *covGTRepo) {
	t.Helper()
	runCLI(t, r.clone, "", "checkout", "12345").wantCode(t, 0)
}

func TestCovGTTreeRebaseEdges(t *testing.T) {
	t.Run("json and xml together", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		runCLI(t, r.clone, "", "tree", "rebase", "--json", "--xml").wantCode(t, 64)
	})
	t.Run("directory under .ger is not a change", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		dir := filepath.Join(r.clone, ".ger", "notes")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		res := runCLI(t, dir, "", "tree", "rebase")
		res.wantCode(t, 1)
		res.wantErr(t, "does not look like a ger worktree")
	})
	t.Run("empty work dir uses process cwd", func(t *testing.T) {
		covGTNewRepo(t, true)
		runCLI(t, "", "", "tree", "rebase").wantCode(t, 1)
	})
	t.Run("fetch failure", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		r.setOrigin("file://127.0.0.1" + filepath.Join(filepath.Dir(r.bare), "missing.git"))
		res := runCLI(t, r.worktree(), "", "tree", "rebase")
		res.wantCode(t, 1)
		res.wantErr(t, "Failed to fetch origin")
	})
	t.Run("interactive", func(t *testing.T) {
		r := covGTNewRepo(t, true)
		covGTSetupWorktree(t, r, "12345")
		t.Setenv("GIT_SEQUENCE_EDITOR", "true")
		t.Setenv("GIT_EDITOR", "true")
		res := runCLI(t, r.worktree(), "", "tree", "rebase", "-i")
		res.wantCode(t, 0)
		res.wantOut(t, "Rebase complete")
	})
}
