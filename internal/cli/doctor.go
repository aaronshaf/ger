package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/config"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/git"
	"github.com/aaronshaf/ger/internal/output"
)

type doctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "ok", "warn", "fail"
	Detail string `json:"detail"`
}

func formatAccountSummary(acct *gerrit.AccountInfo) string {
	if acct == nil {
		return "authenticated"
	}
	name := acct.Label()
	var parts []string
	parts = append(parts, name)
	if acct.Email != "" && acct.Email != name {
		parts = append(parts, "<"+acct.Email+">")
	}
	if acct.Username != "" && acct.Username != name {
		parts = append(parts, "("+acct.Username+")")
	}
	return strings.Join(parts, " ")
}

func runDoctorChecks(ctx context.Context, env *Env) []doctorCheck {
	checks := make([]doctorCheck, 0, 7)

	// 1. config
	cfgPath, pathErr := config.Path()
	var cfgInfo os.FileInfo
	var statErr error
	if pathErr == nil {
		cfgInfo, statErr = os.Stat(cfgPath)
	}
	cfg, cfgErr := env.readConfig(ctx, io.Discard)
	switch {
	case cfgErr != nil:
		checks = append(checks, doctorCheck{
			Name:   "config",
			Status: "fail",
			Detail: cfgErr.Error(),
		})
	case pathErr == nil && statErr == nil:
		if runtime.GOOS != "windows" && cfgInfo.Mode().Perm()&0o077 != 0 {
			checks = append(checks, doctorCheck{
				Name:   "config",
				Status: "warn",
				Detail: fmt.Sprintf("%s (permissions %04o are accessible by group/others; run: chmod 600 %s)", cfgPath, cfgInfo.Mode().Perm(), cfgPath),
			})
		} else {
			detail := fmt.Sprintf("%s (%s)", cfgPath, cfg.NormalizedHost())
			if cfg.ActiveProfile != "" {
				detail = fmt.Sprintf("%s (profile: %s, %s)", cfgPath, cfg.ActiveProfile, cfg.NormalizedHost())
			}
			checks = append(checks, doctorCheck{
				Name:   "config",
				Status: "ok",
				Detail: detail,
			})
		}
	default:
		checks = append(checks, doctorCheck{
			Name:   "config",
			Status: "ok",
			Detail: fmt.Sprintf("environment variables (%s)", cfg.NormalizedHost()),
		})
	}

	// 2 & 3. gerrit_auth and server_version
	var client *gerrit.Client
	if cfg == nil {
		checks = append(checks,
			doctorCheck{Name: "gerrit_auth", Status: "fail", Detail: "skipped (config not loaded)"},
			doctorCheck{Name: "server_version", Status: "fail", Detail: "skipped (config not loaded)"},
		)
	} else {
		var clientErr error
		client, clientErr = newGerritClient(cfg, "ger/"+env.Version)
		if clientErr != nil {
			checks = append(checks,
				doctorCheck{Name: "gerrit_auth", Status: "fail", Detail: clientErr.Error()},
				doctorCheck{Name: "server_version", Status: "fail", Detail: clientErr.Error()},
			)
		} else {
			acct, authErr := client.TestConnection(ctx)
			if authErr != nil {
				checks = append(checks, doctorCheck{Name: "gerrit_auth", Status: "fail", Detail: authErr.Error()})
			} else {
				checks = append(checks, doctorCheck{Name: "gerrit_auth", Status: "ok", Detail: formatAccountSummary(acct)})
			}

			ver, verErr := client.ServerVersion(ctx)
			if verErr != nil {
				checks = append(checks, doctorCheck{Name: "server_version", Status: "fail", Detail: verErr.Error()})
			} else {
				checks = append(checks, doctorCheck{Name: "server_version", Status: "ok", Detail: ver})
			}
		}
	}

	// 4. git_repo
	root, rootErr := git.RepoRoot(ctx, env.WorkDir)
	inRepo := rootErr == nil
	if !inRepo {
		checks = append(checks, doctorCheck{
			Name:   "git_repo",
			Status: "warn",
			Detail: "not inside a git repository",
		})
	} else {
		checks = append(checks, doctorCheck{
			Name:   "git_repo",
			Status: "ok",
			Detail: root,
		})
	}

	// 5. git_remote
	switch {
	case !inRepo:
		checks = append(checks, doctorCheck{Name: "git_remote", Status: "warn", Detail: "skipped (not in a git repository)"})
	case cfg == nil:
		checks = append(checks, doctorCheck{Name: "git_remote", Status: "warn", Detail: "skipped (config not loaded)"})
	default:
		remotes := git.Remotes(ctx, env.WorkDir, "push")
		remote := git.FindMatchingRemote(ctx, env.WorkDir, cfg.NormalizedHost(), "push")
		if remote == "" {
			checks = append(checks, doctorCheck{
				Name:   "git_remote",
				Status: "warn",
				Detail: fmt.Sprintf("no push remote matching %s", cfg.NormalizedHost()),
			})
		} else {
			detail := remote
			if u := remotes[remote]; u != "" {
				detail = fmt.Sprintf("%s (%s)", remote, u)
			}
			checks = append(checks, doctorCheck{Name: "git_remote", Status: "ok", Detail: detail})
		}
	}

	// 6. commit_msg_hook
	if !inRepo {
		checks = append(checks, doctorCheck{Name: "commit_msg_hook", Status: "warn", Detail: "skipped (not in a git repository)"})
	} else {
		hasHook, err := git.HasCommitMsgHook(ctx, env.WorkDir)
		switch {
		case err != nil:
			checks = append(checks, doctorCheck{Name: "commit_msg_hook", Status: "warn", Detail: err.Error()})
		case !hasHook:
			checks = append(checks, doctorCheck{Name: "commit_msg_hook", Status: "warn", Detail: "not installed or not executable (run: ger install-hook)"})
		default:
			checks = append(checks, doctorCheck{Name: "commit_msg_hook", Status: "ok", Detail: "installed"})
		}
	}

	// 7. head_change_id
	if !inRepo {
		checks = append(checks, doctorCheck{Name: "head_change_id", Status: "warn", Detail: "skipped (not in a git repository)"})
	} else {
		cid, err := git.ChangeIDFromHead(ctx, env.WorkDir)
		if err != nil || cid == "" {
			checks = append(checks, doctorCheck{Name: "head_change_id", Status: "ok", Detail: "none"})
		} else {
			checks = append(checks, doctorCheck{Name: "head_change_id", Status: "ok", Detail: cid})
		}
	}

	return checks
}

func newDoctorCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Run non-destructive diagnostics for Gerrit config, auth, and git setup",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}

			checks := runDoctorChecks(cmd.Context(), env)
			hasFail := false
			hasWarn := false
			for _, c := range checks {
				switch c.Status {
				case "fail":
					hasFail = true
				case "warn":
					hasWarn = true
				}
			}

			overall := "ok"
			if hasFail {
				overall = "fail"
			} else if hasWarn {
				overall = "warn"
			}

			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status": overall,
					"ok":     !hasFail,
					"checks": checks,
				}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<doctor_result>")
				env.printf("  <status>%s</status>\n", overall)
				env.printf("  <ok>%t</ok>\n", !hasFail)
				env.println("  <checks>")
				for _, c := range checks {
					env.printf(`    <check name="%s" status="%s">`+"\n", output.EscapeXML(c.Name), output.EscapeXML(c.Status))
					env.printf("      <detail>%s</detail>\n", output.CDATA(c.Detail))
					env.println("    </check>")
				}
				env.println("  </checks>")
				env.println("</doctor_result>")
			default:
				s := env.outStyle()
				env.println(s.Bold("ger doctor"))
				env.println("")
				for _, c := range checks {
					var icon string
					switch c.Status {
					case "ok":
						icon = s.Green("✓")
					case "warn":
						icon = s.Yellow("!")
					default:
						icon = s.Red("✗")
					}
					env.printf("  %s %-16s %s\n", icon, c.Name, c.Detail)
				}
			}

			if hasFail {
				return apperr.ExitWith(apperr.ExitError, "Doctor found issues", true)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "doctor_result")
	return cmd
}
