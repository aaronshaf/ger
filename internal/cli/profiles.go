package cli

import (
	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/config"
	"github.com/aaronshaf/ger/internal/output"
)

func newProfilesCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool

	runList := func() error {
		if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
			return err
		}
		profiles, defaultProfile, err := config.ListProfiles(env.Stderr)
		if err != nil {
			return err
		}
		switch {
		case jsonOut:
			env.println(output.JSON(map[string]any{
				"status":          "success",
				"default_profile": defaultProfile,
				"profiles":        profiles,
			}))
		case xmlOut:
			env.println(output.XMLHeader)
			env.println("<profiles_result>")
			env.println("  <status>success</status>")
			if defaultProfile != "" {
				env.printf("  <default_profile>%s</default_profile>\n", output.EscapeXML(defaultProfile))
			}
			env.println("  <profiles>")
			for _, p := range profiles {
				env.println("    <profile>")
				env.printf("      <name>%s</name>\n", output.EscapeXML(p.Name))
				env.printf("      <host>%s</host>\n", output.EscapeXML(p.Host))
				env.printf("      <username>%s</username>\n", output.EscapeXML(p.Username))
				env.printf("      <default>%t</default>\n", p.Default)
				if p.RetriggerComment != "" {
					env.printf("      <retrigger_comment>%s</retrigger_comment>\n", output.CDATA(p.RetriggerComment))
				}
				env.println("    </profile>")
			}
			env.println("  </profiles>")
			env.println("</profiles_result>")
		default:
			if len(profiles) == 0 {
				env.println("No named profiles configured. Run \"ger setup --profile <name>\" to add one.")
				return nil
			}
			for _, p := range profiles {
				marker := " "
				if p.Default {
					marker = "*"
				}
				env.printf("%s %s  %s (%s)\n", marker, p.Name, p.Host, p.Username)
			}
		}
		return nil
	}

	cmd := &cobra.Command{
		Use:   "profiles",
		Short: "List or manage named Gerrit host profiles",
		Args:  cobra.NoArgs,
		RunE:  func(_ *cobra.Command, _ []string) error { return runList() },
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "profiles_result")

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List configured named profiles",
		Args:  cobra.NoArgs,
		RunE:  func(_ *cobra.Command, _ []string) error { return runList() },
	}
	listCmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	listCmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(listCmd, "profiles_result")

	var useJSON, useXML bool
	useCmd := &cobra.Command{
		Use:   "use <name>",
		Short: "Set the default named profile",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := checkFormatFlags(useJSON, useXML); err != nil {
				return err
			}
			name := args[0]
			if err := config.SetDefaultProfile(name); err != nil {
				return err
			}
			switch {
			case useJSON:
				env.println(output.JSON(map[string]any{
					"status":          "success",
					"default_profile": name,
				}))
			case useXML:
				env.println(output.XMLHeader)
				env.println("<profiles_use_result>")
				env.println("  <status>success</status>")
				env.printf("  <default_profile>%s</default_profile>\n", output.EscapeXML(name))
				env.println("</profiles_use_result>")
			default:
				env.printf("✓ Default profile set to %s\n", name)
			}
			return nil
		},
	}
	useCmd.Flags().BoolVar(&useJSON, "json", false, "JSON output for programmatic consumption")
	useCmd.Flags().BoolVar(&useXML, "xml", false, "XML output for LLM consumption")
	setXMLTag(useCmd, "profiles_use_result")

	var delJSON, delXML bool
	deleteCmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a named profile",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := checkFormatFlags(delJSON, delXML); err != nil {
				return err
			}
			name := args[0]
			if err := config.DeleteProfile(name); err != nil {
				return err
			}
			switch {
			case delJSON:
				env.println(output.JSON(map[string]any{
					"status":  "success",
					"deleted": name,
				}))
			case delXML:
				env.println(output.XMLHeader)
				env.println("<profiles_delete_result>")
				env.println("  <status>success</status>")
				env.printf("  <deleted>%s</deleted>\n", output.EscapeXML(name))
				env.println("</profiles_delete_result>")
			default:
				env.printf("✓ Deleted profile %s\n", name)
			}
			return nil
		},
	}
	deleteCmd.Flags().BoolVar(&delJSON, "json", false, "JSON output for programmatic consumption")
	deleteCmd.Flags().BoolVar(&delXML, "xml", false, "XML output for LLM consumption")
	setXMLTag(deleteCmd, "profiles_delete_result")

	cmd.AddCommand(listCmd, useCmd, deleteCmd)
	return cmd
}
