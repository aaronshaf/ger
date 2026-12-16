package cli

import (
	"bufio"
	"context"
	"math"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/config"
	"github.com/aaronshaf/ger/internal/output"
)

func newSetupCmd(env *Env) *cobra.Command {
	var setDefault bool
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Configure Gerrit credentials",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSetupWithOptions(cmd.Context(), env, env.Profile, setDefault)
		},
	}
	cmd.Flags().BoolVar(&setDefault, "default", false, "Set this named profile as defaultProfile (used with --profile)")
	return cmd
}

func newInitCmd(env *Env) *cobra.Command {
	var setDefault bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Initialize Gerrit credentials (alias for setup)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSetupWithOptions(cmd.Context(), env, env.Profile, setDefault)
		},
	}
	cmd.Flags().BoolVar(&setDefault, "default", false, "Set this named profile as defaultProfile (used with --profile)")
	return cmd
}

func runSetup(ctx context.Context, env *Env) error {
	return runSetupWithOptions(ctx, env, env.Profile, false)
}

func runSetupWithOptions(ctx context.Context, env *Env, profileName string, setDefault bool) error {
	s := env.outStyle()
	profileName = strings.TrimSpace(profileName)
	if setDefault && profileName == "" {
		return apperr.New(apperr.KindUsage, "--default requires --profile <name>")
	}
	var existing *config.Config
	if profileName != "" {
		if err := config.ValidateProfileName(profileName); err != nil {
			return err
		}
		existing, _ = config.ReadWithOptions(nil, config.ReadOptions{Profile: profileName})
	} else {
		existing, _ = config.Read(nil)
	}

	env.println(s.Bold("Gerrit CLI Setup"))
	env.println("")
	if existing != nil {
		env.println(s.Dim("(Press Enter to keep existing values)"))
	} else {
		env.println(s.Cyan("Please provide your Gerrit connection details:"))
		env.println(s.Dim("Example URL: https://gerrit.example.com"))
		env.println(s.Dim("You can find your HTTP password in Gerrit Settings > HTTP Credentials"))
	}
	env.println("")

	reader := bufio.NewReader(env.Stdin)

	promptLine := func(label, def string) (string, error) {
		if def != "" {
			env.printf("%s [%s]: ", label, def)
		} else {
			env.printf("%s: ", label)
		}
		line, err := reader.ReadString('\n')
		if err != nil && len(line) == 0 {
			return "", apperr.Wrap(apperr.KindConfig, err, "Setup cancelled")
		}
		val := strings.TrimSpace(line)
		if val == "" {
			return def, nil
		}
		return val, nil
	}

	promptSecret := func(label, existingVal string) (string, error) {
		if existingVal != "" {
			env.printf("%s (press Enter to keep existing): ", label)
		} else {
			env.printf("%s: ", label)
		}
		if f, ok := env.Stdin.(*os.File); ok {
			if fd := f.Fd(); fd <= math.MaxInt && isTerminal(int(fd)) {
				raw, err := readPassword(int(fd))
				env.println("")
				if err != nil {
					return "", apperr.Wrap(apperr.KindConfig, err, "Setup cancelled")
				}
				val := strings.TrimSpace(string(raw))
				if val == "" {
					return existingVal, nil
				}
				return val, nil
			}
		}
		line, err := reader.ReadString('\n')
		if err != nil && len(line) == 0 {
			return "", apperr.Wrap(apperr.KindConfig, err, "Setup cancelled")
		}
		val := strings.TrimSpace(line)
		if val == "" {
			return existingVal, nil
		}
		return val, nil
	}

	var defHost, defUser, defPass, defRetrigger string
	if existing != nil {
		defHost = existing.Host
		defUser = existing.Username
		defPass = existing.Password
		defRetrigger = existing.RetriggerComment
	}

	host, err := promptLine("Gerrit Host URL (e.g., https://gerrit.example.com)", defHost)
	if err != nil {
		return err
	}
	username, err := promptLine("Username (your Gerrit username)", defUser)
	if err != nil {
		return err
	}
	password, err := promptSecret("HTTP Password (generated from Gerrit settings)", defPass)
	if err != nil {
		return err
	}

	env.println("")
	env.println(s.Yellow("Optional: CI Retrigger"))
	env.println(s.Dim("Comment to post when triggering a CI build (e.g. a magic trigger string your CI watches for)"))
	retrigger, err := promptLine("CI retrigger comment (leave blank to skip)", defRetrigger)
	if err != nil {
		return err
	}

	cfg := &config.Config{
		Host:             config.NormalizeHost(host),
		Username:         strings.TrimSpace(username),
		Password:         password,
		RetriggerComment: strings.TrimSpace(retrigger),
	}
	if err := cfg.Validate(); err != nil {
		return err
	}

	env.println("")
	env.println("Verifying credentials...")
	client, err := newGerritClient(cfg, "ger/"+env.Version)
	if err != nil {
		return err
	}
	if _, err := client.ServerVersion(ctx); err != nil {
		if ae, ok := apperr.As(err); ok {
			switch ae.StatusCode {
			case 401:
				return apperr.New(apperr.KindAuth, "Invalid credentials. Please check your username and password.")
			case 403:
				return apperr.New(apperr.KindAuth, "Access denied. Please verify your credentials and server permissions.")
			}
		}
		return err
	}
	env.println(s.Green("Successfully authenticated"))

	if profileName != "" {
		if err := config.WriteProfile(profileName, cfg, setDefault); err != nil {
			return err
		}
	} else if err := config.Write(cfg); err != nil {
		return err
	}
	env.println("")
	env.println(s.Green("Configuration saved successfully!"))
	env.println("You can now use:")
	env.println(`  • "ger mine" to view your changes`)
	env.println(`  • "ger show <change-id>" to view change details`)
	return nil
}

func newStatusCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Check connection status",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			_, connErr := client.TestConnection(cmd.Context())
			connected := connErr == nil

			switch {
			case jsonOut:
				st := "success"
				if !connected {
					st = "error"
				}
				env.println(output.JSON(map[string]any{
					"status":    st,
					"connected": connected,
				}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<status_result>")
				env.printf("  <connected>%t</connected>\n", connected)
				env.println("</status_result>")
			default:
				if connected {
					env.println("✓ Connected to Gerrit successfully!")
				} else {
					env.println("✗ Failed to connect to Gerrit")
					env.println("Please check your credentials and network connection")
				}
			}

			if !connected {
				return apperr.ExitWith(apperr.ExitCode(connErr), "Connection failed", true)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "status_result")
	return cmd
}
