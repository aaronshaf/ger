package cli

import (
	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

func newProjectsCmd(env *Env) *cobra.Command {
	var (
		pattern string
		jsonOut bool
		xmlOut  bool
	)
	cmd := &cobra.Command{
		Use:   "projects",
		Short: "List Gerrit projects",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			projects, err := client.ListProjects(cmd.Context(), pattern)
			if err != nil {
				return err
			}

			if len(projects) == 0 {
				switch {
				case jsonOut:
					env.println(output.JSON(map[string]any{"status": "success", "projects": []any{}}))
				case xmlOut:
					env.println(output.XMLHeader)
					env.println("<projects_result>")
					env.println("  <status>success</status>")
					env.println("  <projects />")
					env.println("</projects_result>")
				default:
					env.println("No projects found")
				}
				return nil
			}

			switch {
			case jsonOut:
				items := make([]map[string]any, 0, len(projects))
				for _, p := range projects {
					m := map[string]any{"id": p.ID, "name": p.Name}
					if p.Parent != "" {
						m["parent"] = p.Parent
					}
					if p.State != "" {
						m["state"] = p.State
					}
					items = append(items, m)
				}
				env.println(output.JSON(map[string]any{
					"status":   "success",
					"count":    len(items),
					"projects": items,
				}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<projects_result>")
				env.println("  <status>success</status>")
				env.println("  <projects>")
				for _, p := range projects {
					env.println("    <project>")
					env.printf("      <id>%s</id>\n", output.EscapeXML(p.ID))
					env.printf("      <name>%s</name>\n", output.EscapeXML(p.Name))
					if p.Parent != "" {
						env.printf("      <parent>%s</parent>\n", output.EscapeXML(p.Parent))
					}
					if p.State != "" {
						env.printf("      <state>%s</state>\n", output.EscapeXML(p.State))
					}
					env.println("    </project>")
				}
				env.println("  </projects>")
				env.println("</projects_result>")
			default:
				for _, p := range projects {
					env.println(p.Name)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&pattern, "pattern", "", "Filter projects by name pattern (regex)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "projects_result")
	attachProjectsAdminCmds(cmd, env)
	return cmd
}

func newGroupsCmd(env *Env) *cobra.Command {
	var (
		pattern string
		owned   bool
		project string
		user    string
		limit   int
		jsonOut bool
		xmlOut  bool
	)
	cmd := &cobra.Command{
		Use:   "groups",
		Short: "List Gerrit groups",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			lim := limit
			if lim < 1 {
				lim = 25
			}
			groups, err := client.ListGroups(cmd.Context(), gerrit.ListGroupsOptions{
				Pattern: pattern,
				Owned:   owned,
				Project: project,
				User:    user,
				Limit:   lim,
			})
			if err != nil {
				return err
			}

			if len(groups) == 0 {
				switch {
				case jsonOut:
					env.println(output.JSON(map[string]any{"status": "success", "count": 0, "groups": []any{}}))
				case xmlOut:
					env.println(output.XMLHeader)
					env.println("<groups_result>")
					env.println("  <status>success</status>")
					env.println("  <count>0</count>")
					env.println("  <groups />")
					env.println("</groups_result>")
				default:
					env.println("No groups found")
				}
				return nil
			}

			switch {
			case jsonOut:
				items := make([]map[string]any, 0, len(groups))
				for _, g := range groups {
					items = append(items, groupToMap(g))
				}
				env.println(output.JSON(map[string]any{
					"status": "success",
					"count":  len(items),
					"groups": items,
				}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<groups_result>")
				env.println("  <status>success</status>")
				env.printf("  <count>%d</count>\n", len(groups))
				env.println("  <groups>")
				for _, g := range groups {
					env.println("    <group>")
					writeGroupXMLFields(env, "      ", g)
					env.println("    </group>")
				}
				env.println("  </groups>")
				env.println("</groups_result>")
			default:
				env.printf("Available groups (%d):\n\n", len(groups))
				for _, g := range groups {
					name := g.Name
					if name == "" {
						name = g.ID
					}
					env.println(name)
					if g.Description != "" {
						env.printf("  Description: %s\n", g.Description)
					}
					if g.Owner != "" {
						env.printf("  Owner: %s\n", g.Owner)
					}
					env.println("")
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&pattern, "pattern", "", "Filter groups by name pattern")
	cmd.Flags().BoolVar(&owned, "owned", false, "Show only groups owned by you")
	cmd.Flags().StringVar(&project, "project", "", "Show groups for specific project")
	cmd.Flags().StringVar(&user, "user", "", "Show groups a user belongs to")
	cmd.Flags().IntVar(&limit, "limit", 25, "Maximum number of results")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "groups_result")
	attachGroupsAdminCmds(cmd, env)
	return cmd
}

func groupToMap(g gerrit.GroupInfo) map[string]any {
	m := map[string]any{"id": g.ID}
	if g.Name != "" {
		m["name"] = g.Name
	}
	if g.Description != "" {
		m["description"] = g.Description
	}
	if g.Owner != "" {
		m["owner"] = g.Owner
	}
	if g.OwnerID != "" {
		m["owner_id"] = g.OwnerID
	}
	if g.GroupID != nil {
		m["group_id"] = *g.GroupID
	}
	if g.Options != nil && g.Options.VisibleToAll != nil {
		m["visible_to_all"] = *g.Options.VisibleToAll
	}
	if g.CreatedOn != "" {
		m["created_on"] = g.CreatedOn
	}
	if g.URL != "" {
		m["url"] = g.URL
	}
	return m
}

func writeGroupXMLFields(env *Env, indent string, g gerrit.GroupInfo) {
	env.printf("%s<id>%s</id>\n", indent, output.CDATA(g.ID))
	if g.Name != "" {
		env.printf("%s<name>%s</name>\n", indent, output.CDATA(g.Name))
	}
	if g.Description != "" {
		env.printf("%s<description>%s</description>\n", indent, output.CDATA(g.Description))
	}
	if g.Owner != "" {
		env.printf("%s<owner>%s</owner>\n", indent, output.CDATA(g.Owner))
	}
	if g.OwnerID != "" {
		env.printf("%s<owner_id>%s</owner_id>\n", indent, output.CDATA(g.OwnerID))
	}
	if g.GroupID != nil {
		env.printf("%s<group_id>%d</group_id>\n", indent, *g.GroupID)
	}
	if g.Options != nil && g.Options.VisibleToAll != nil {
		env.printf("%s<visible_to_all>%t</visible_to_all>\n", indent, *g.Options.VisibleToAll)
	}
	if g.CreatedOn != "" {
		env.printf("%s<created_on>%s</created_on>\n", indent, output.CDATA(g.CreatedOn))
	}
	if g.URL != "" {
		env.printf("%s<url>%s</url>\n", indent, output.CDATA(g.URL))
	}
}

func newGroupsShowCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "groups-show <group-id>",
		Short: "Show detailed information about a Gerrit group",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			group, err := client.GetGroupDetail(cmd.Context(), args[0])
			if err != nil {
				return err
			}

			switch {
			case jsonOut:
				gm := groupToMap(group.GroupInfo)
				members := make([]map[string]any, 0, len(group.Members))
				for _, m := range group.Members {
					members = append(members, accountToMap(m))
				}
				subgroups := make([]map[string]any, 0, len(group.Includes))
				for _, sg := range group.Includes {
					sm := map[string]any{"id": sg.ID}
					if sg.Name != "" {
						sm["name"] = sg.Name
					}
					subgroups = append(subgroups, sm)
				}
				gm["members"] = members
				gm["subgroups"] = subgroups
				env.println(output.JSON(map[string]any{"status": "success", "group": gm}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<group_detail_result>")
				env.println("  <status>success</status>")
				env.println("  <group>")
				writeGroupXMLFields(env, "    ", group.GroupInfo)
				if len(group.Members) > 0 {
					env.println("    <members>")
					for _, m := range group.Members {
						env.println("      <member>")
						env.printf("        <account_id>%d</account_id>\n", m.AccountID)
						if m.Name != "" {
							env.printf("        <name>%s</name>\n", output.CDATA(m.Name))
						}
						if m.Email != "" {
							env.printf("        <email>%s</email>\n", output.CDATA(m.Email))
						}
						if m.Username != "" {
							env.printf("        <username>%s</username>\n", output.CDATA(m.Username))
						}
						env.println("      </member>")
					}
					env.println("    </members>")
				}
				if len(group.Includes) > 0 {
					env.println("    <subgroups>")
					for _, sg := range group.Includes {
						env.println("      <subgroup>")
						env.printf("        <id>%s</id>\n", output.CDATA(sg.ID))
						if sg.Name != "" {
							env.printf("        <name>%s</name>\n", output.CDATA(sg.Name))
						}
						env.println("      </subgroup>")
					}
					env.println("    </subgroups>")
				}
				env.println("  </group>")
				env.println("</group_detail_result>")
			default:
				name := group.Name
				if name == "" {
					name = group.ID
				}
				env.printf("Group: %s\n", name)
				env.printf("ID: %s\n", group.ID)
				if group.GroupID != nil {
					env.printf("Numeric ID: %d\n", *group.GroupID)
				}
				if group.Owner != "" {
					env.printf("Owner: %s\n", group.Owner)
				}
				if group.Description != "" {
					env.printf("Description: %s\n", group.Description)
				}
				if group.Options != nil && group.Options.VisibleToAll != nil {
					yn := "No"
					if *group.Options.VisibleToAll {
						yn = "Yes"
					}
					env.printf("Visible to all: %s\n", yn)
				}
				if group.CreatedOn != "" {
					env.printf("Created: %s\n", group.CreatedOn)
				}
				if len(group.Members) > 0 {
					env.printf("\nMembers (%d):\n", len(group.Members))
					for _, m := range group.Members {
						label := m.Label()
						env.printf("  • %s\n", label)
						if m.Email != "" {
							env.printf("    Email: %s\n", m.Email)
						}
						if m.Username != "" && m.Username != label {
							env.printf("    Username: %s\n", m.Username)
						}
					}
				} else {
					env.println("\nMembers: None")
				}
				if len(group.Includes) > 0 {
					env.printf("\nSubgroups (%d):\n", len(group.Includes))
					for _, sg := range group.Includes {
						sn := sg.Name
						if sn == "" {
							sn = sg.ID
						}
						env.printf("  • %s\n", sn)
					}
				} else {
					env.println("\nSubgroups: None")
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "group_detail_result")
	return cmd
}

func newGroupsMembersCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "groups-members <group-id>",
		Short: "List all members of a Gerrit group",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			groupID := args[0]
			client, _, err := env.client()
			if err != nil {
				return err
			}
			members, err := client.GetGroupMembers(cmd.Context(), groupID)
			if err != nil {
				return err
			}

			if len(members) == 0 {
				switch {
				case jsonOut:
					env.println(output.JSON(map[string]any{"status": "success", "group_id": groupID, "count": 0, "members": []any{}}))
				case xmlOut:
					env.println(output.XMLHeader)
					env.println("<group_members_result>")
					env.println("  <status>success</status>")
					env.printf("  <group_id>%s</group_id>\n", output.CDATA(groupID))
					env.println("  <count>0</count>")
					env.println("  <members />")
					env.println("</group_members_result>")
				default:
					env.printf("Group %q has no members\n", groupID)
				}
				return nil
			}

			switch {
			case jsonOut:
				items := make([]map[string]any, 0, len(members))
				for _, m := range members {
					items = append(items, accountToMap(m))
				}
				env.println(output.JSON(map[string]any{
					"status":   "success",
					"group_id": groupID,
					"count":    len(items),
					"members":  items,
				}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<group_members_result>")
				env.println("  <status>success</status>")
				env.printf("  <group_id>%s</group_id>\n", output.CDATA(groupID))
				env.printf("  <count>%d</count>\n", len(members))
				env.println("  <members>")
				for _, m := range members {
					env.println("    <member>")
					env.printf("      <account_id>%d</account_id>\n", m.AccountID)
					if m.Name != "" {
						env.printf("      <name>%s</name>\n", output.CDATA(m.Name))
					}
					if m.Email != "" {
						env.printf("      <email>%s</email>\n", output.CDATA(m.Email))
					}
					if m.Username != "" {
						env.printf("      <username>%s</username>\n", output.CDATA(m.Username))
					}
					env.println("    </member>")
				}
				env.println("  </members>")
				env.println("</group_members_result>")
			default:
				env.printf("Members of %q (%d):\n\n", groupID, len(members))
				for _, m := range members {
					label := m.Label()
					env.println(label)
					if m.Email != "" {
						env.printf("  Email: %s\n", m.Email)
					}
					if m.Username != "" && m.Username != m.Name {
						env.printf("  Username: %s\n", m.Username)
					}
					env.printf("  Account ID: %d\n\n", m.AccountID)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "group_members_result")
	return cmd
}
