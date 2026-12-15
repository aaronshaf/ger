package cli

import (
	"context"
	"encoding/json"
	"io"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

func attachProjectsAdminCmds(projectsCmd *cobra.Command, env *Env) {
	if projectsCmd == nil {
		return
	}
	for _, sub := range projectsCmd.Commands() {
		if sub.Name() == "branches" {
			return
		}
	}
	projectsCmd.AddCommand(
		newProjectsGetCmd(env),
		newProjectsCreateCmd(env),
		newProjectsDescriptionCmd(env),
		newProjectsParentCmd(env),
		newProjectsHeadCmd(env),
		newProjectsConfigCmd(env),
		newProjectsChildrenCmd(env),
		newProjectsAccessCmd(env),
		newProjectsGCCmd(env),
		newProjectsIndexCmd(env),
		newProjectsBanCmd(env),
		newProjectsStatsCmd(env),
		newProjectsBranchesCmd(env),
		newProjectsTagsCmd(env),
		newProjectsCommitsCmd(env),
		newProjectsDashboardsCmd(env),
		newProjectsLabelsCmd(env),
		newProjectsSubmitRequirementsCmd(env),
	)
}

func addProjectsFormatFlags(cmd *cobra.Command, jsonOut, xmlOut *bool) {
	cmd.Flags().BoolVar(jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(xmlOut, "xml", false, "XML output for LLM consumption")
}

func projectsSuccessJSON(env *Env, extra map[string]any) {
	if extra == nil {
		extra = map[string]any{}
	}
	extra["status"] = "success"
	env.println(output.JSON(extra))
}

func projectsSuccessXML(env *Env, tag string, inner func()) {
	env.println(output.XMLHeader)
	env.printf("<%s>\n", tag)
	env.println("  <status>success</status>")
	if inner != nil {
		inner()
	}
	env.printf("</%s>\n", tag)
}

func writeJSONArrayXML(env *Env, indent, tag string, items []map[string]any) {
	if len(items) == 0 {
		env.printf("%s<%s />\n", indent, tag)
		return
	}
	env.printf("%s<%s>\n", indent, tag)
	for _, item := range items {
		env.printf("%s  <item>\n", indent)
		writeMapXML(env, indent+"    ", item)
		env.printf("%s  </item>\n", indent)
	}
	env.printf("%s</%s>\n", indent, tag)
}

func writeMapXML(env *Env, indent string, m map[string]any) {
	tree, err := jsonTree(m)
	if err != nil {
		return
	}
	obj, ok := tree.(map[string]any)
	if !ok {
		return
	}
	var sb strings.Builder
	for _, k := range sortedKeysStatusFirst(obj) {
		writeXMLNode(&sb, k, obj[k], indent)
	}
	env.printf("%s", sb.String())
}

func readJSONFlag(raw string) (map[string]any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, apperr.New(apperr.KindUsage, "JSON input cannot be empty")
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, apperr.Wrap(apperr.KindUsage, err, "invalid JSON: %v", err)
	}
	if m == nil {
		return nil, apperr.New(apperr.KindUsage, "invalid JSON: expected a JSON object, got null")
	}
	return m, nil
}

func projectInfoMaps(projects []gerrit.ProjectInfo) []map[string]any {
	out := make([]map[string]any, 0, len(projects))
	for _, p := range projects {
		m := map[string]any{"id": p.ID, "name": p.Name}
		if p.Parent != "" {
			m["parent"] = p.Parent
		}
		if p.State != "" {
			m["state"] = p.State
		}
		if p.Description != "" {
			m["description"] = p.Description
		}
		out = append(out, m)
	}
	return out
}

func branchMaps(branches []gerrit.BranchInfo) []map[string]any {
	out := make([]map[string]any, 0, len(branches))
	for _, b := range branches {
		m := map[string]any{"ref": b.Ref}
		if b.Revision != "" {
			m["revision"] = b.Revision
		}
		if b.CanDelete {
			m["can_delete"] = true
		}
		out = append(out, m)
	}
	return out
}

func tagMaps(tags []gerrit.TagInfo) []map[string]any {
	out := make([]map[string]any, 0, len(tags))
	for _, tg := range tags {
		m := map[string]any{"ref": tg.Ref}
		if tg.Revision != "" {
			m["revision"] = tg.Revision
		}
		if tg.Message != "" {
			m["message"] = tg.Message
		}
		out = append(out, m)
	}
	return out
}

func newProjectsGetCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "get <project>",
		Short: "Get Gerrit project details",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			p, err := client.GetProject(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			pm := projectInfoMaps([]gerrit.ProjectInfo{*p})[0]
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{"project": pm})
			case xmlOut:
				projectsSuccessXML(env, "project_get_result", func() {
					env.println("  <project>")
					writeMapXML(env, "    ", pm)
					env.println("  </project>")
				})
			default:
				env.printf("%s (%s)\n", p.Name, p.ID)
			}
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_get_result")
	return cmd
}

func newProjectsCreateCmd(env *Env) *cobra.Command {
	var (
		description     string
		parent          string
		emptyCommit     bool
		permissionsOnly bool
		jsonOut, xmlOut bool
	)
	cmd := &cobra.Command{
		Use:   "create <project>",
		Short: "Create or update a Gerrit project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			input := gerrit.ProjectInput{
				Description:       description,
				Parent:            parent,
				CreateEmptyCommit: emptyCommit,
				PermissionsOnly:   permissionsOnly,
			}
			p, err := client.CreateProject(cmd.Context(), args[0], input)
			if err != nil {
				return err
			}
			pm := projectInfoMaps([]gerrit.ProjectInfo{*p})[0]
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{"project": pm})
			case xmlOut:
				projectsSuccessXML(env, "project_create_result", func() {
					env.println("  <project>")
					writeMapXML(env, "    ", pm)
					env.println("  </project>")
				})
			default:
				env.printf("Created project %s\n", p.Name)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&description, "description", "", "Project description")
	cmd.Flags().StringVar(&parent, "parent", "", "Parent project name")
	cmd.Flags().BoolVar(&emptyCommit, "empty-commit", false, "Create an initial empty commit")
	cmd.Flags().BoolVar(&permissionsOnly, "permissions-only", false, "Create permissions-only project")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_create_result")
	return cmd
}

func newProjectsDescriptionCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "description <project> [description]",
		Short: "Get or set a project's description",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			project := args[0]
			if len(args) == 1 {
				desc, err := client.GetProjectDescription(cmd.Context(), project)
				if err != nil {
					return err
				}
				emitStringResult(env, jsonOut, xmlOut, "project_description_result", "description", desc)
				return nil
			}
			desc, err := client.SetProjectDescription(cmd.Context(), project, args[1], "")
			if err != nil {
				return err
			}
			emitStringResult(env, jsonOut, xmlOut, "project_description_result", "description", desc)
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_description_result")
	return cmd
}

func newProjectsParentCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "parent <project> [parent]",
		Short: "Get or set a project's parent",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			project := args[0]
			if len(args) == 1 {
				parent, err := client.GetProjectParent(cmd.Context(), project)
				if err != nil {
					return err
				}
				emitStringResult(env, jsonOut, xmlOut, "project_parent_result", "parent", parent)
				return nil
			}
			parent, err := client.SetProjectParent(cmd.Context(), project, args[1], "")
			if err != nil {
				return err
			}
			emitStringResult(env, jsonOut, xmlOut, "project_parent_result", "parent", parent)
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_parent_result")
	return cmd
}

func newProjectsHeadCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "head <project> [ref]",
		Short: "Get or set a project's HEAD ref",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			project := args[0]
			if len(args) == 1 {
				ref, err := client.GetProjectHEAD(cmd.Context(), project)
				if err != nil {
					return err
				}
				emitStringResult(env, jsonOut, xmlOut, "project_head_result", "head", ref)
				return nil
			}
			ref, err := client.SetProjectHEAD(cmd.Context(), project, args[1])
			if err != nil {
				return err
			}
			emitStringResult(env, jsonOut, xmlOut, "project_head_result", "head", ref)
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_head_result")
	return cmd
}

func emitStringResult(env *Env, jsonOut, xmlOut bool, tag, key, value string) {
	switch {
	case jsonOut:
		projectsSuccessJSON(env, map[string]any{key: value})
	case xmlOut:
		projectsSuccessXML(env, tag, func() {
			env.printf("  <%s>%s</%s>\n", key, output.CDATA(value), key)
		})
	default:
		env.println(value)
	}
}

func newProjectsConfigCmd(env *Env) *cobra.Command {
	var setJSON string
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "config <project>",
		Short: "Get or set project configuration",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			project := args[0]
			if cmd.Flags().Changed("set-json") {
				cfg, err := readJSONFlag(setJSON)
				if err != nil {
					return err
				}
				out, err := client.SetProjectConfig(cmd.Context(), project, cfg)
				if err != nil {
					return err
				}
				emitMapResult(env, jsonOut, xmlOut, "project_config_result", "config", out)
				return nil
			}
			cfg, err := client.GetProjectConfig(cmd.Context(), project)
			if err != nil {
				return err
			}
			emitMapResult(env, jsonOut, xmlOut, "project_config_result", "config", cfg)
			return nil
		},
	}
	cmd.Flags().StringVar(&setJSON, "set-json", "", "JSON configuration to apply")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_config_result")
	return cmd
}

func emitMapResult(env *Env, jsonOut, xmlOut bool, tag, key string, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	switch {
	case jsonOut:
		projectsSuccessJSON(env, map[string]any{key: data})
	case xmlOut:
		projectsSuccessXML(env, tag, func() {
			env.printf("  <%s>\n", key)
			writeMapXML(env, "    ", data)
			env.printf("  </%s>\n", key)
		})
	default:
		env.println(output.JSON(data))
	}
}

func newProjectsChildrenCmd(env *Env) *cobra.Command {
	var recursive bool
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "children <project>",
		Short: "List child projects",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			children, err := client.ListChildProjects(cmd.Context(), args[0], recursive)
			if err != nil {
				return err
			}
			items := projectInfoMaps(children)
			emitListResult(env, jsonOut, xmlOut, "project_children_result", "projects", items)
			return nil
		},
	}
	cmd.Flags().BoolVar(&recursive, "recursive", false, "Include nested children")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_children_result")
	return cmd
}

func emitListResult(env *Env, jsonOut, xmlOut bool, tag, listKey string, items []map[string]any) {
	if items == nil {
		items = []map[string]any{}
	}
	switch {
	case jsonOut:
		projectsSuccessJSON(env, map[string]any{"count": len(items), listKey: items})
	case xmlOut:
		projectsSuccessXML(env, tag, func() {
			env.printf("  <count>%d</count>\n", len(items))
			writeJSONArrayXML(env, "  ", listKey, items)
		})
	default:
		for _, item := range items {
			switch {
			case item["name"] != nil:
				if name, ok := item["name"].(string); ok {
					env.println(name)
				}
			case item["ref"] != nil:
				if ref, ok := item["ref"].(string); ok {
					env.println(ref)
				}
			case item["id"] != nil:
				if id, ok := item["id"].(string); ok {
					env.println(id)
				}
			case item["path"] != nil:
				if path, ok := item["path"].(string); ok {
					env.println(path)
				}
			case item["new_id"] != nil || item["old_id"] != nil:
				oldID, _ := item["old_id"].(string)
				newID, _ := item["new_id"].(string)
				comment, _ := item["comment"].(string)
				if len(oldID) > 7 {
					oldID = oldID[:7]
				}
				if len(newID) > 7 {
					newID = newID[:7]
				}
				env.printf("%s..%s %s\n", oldID, newID, comment)
			default:
				env.println(output.JSON(item))
			}
		}
	}
}

func newProjectsAccessCmd(env *Env) *cobra.Command {
	var (
		setJSON      string
		checkAccount string
		ref          string
		permission   string
		jsonOut      bool
		xmlOut       bool
	)
	cmd := &cobra.Command{
		Use:   "access <project>",
		Short: "Get, set, or check project access",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			project := args[0]
			hasCheck := checkAccount != "" || ref != "" || permission != ""
			hasSet := cmd.Flags().Changed("set-json")
			if hasCheck && hasSet {
				return apperr.New(apperr.KindUsage, "--set-json cannot be combined with --check-account, --ref, or --permission")
			}
			if hasCheck {
				out, err := client.CheckProjectAccess(cmd.Context(), project, checkAccount, ref, permission)
				if err != nil {
					return err
				}
				emitMapResult(env, jsonOut, xmlOut, "project_access_result", "check", out)
				return nil
			}
			if hasSet {
				input, err := readJSONFlag(setJSON)
				if err != nil {
					return err
				}
				out, err := client.SetProjectAccess(cmd.Context(), project, input)
				if err != nil {
					return err
				}
				emitMapResult(env, jsonOut, xmlOut, "project_access_result", "access", out)
				return nil
			}
			access, err := client.GetProjectAccess(cmd.Context(), project)
			if err != nil {
				return err
			}
			emitMapResult(env, jsonOut, xmlOut, "project_access_result", "access", access)
			return nil
		},
	}
	cmd.Flags().StringVar(&setJSON, "set-json", "", "JSON access rules to apply")
	cmd.Flags().StringVar(&checkAccount, "check-account", "", "Account to check access for")
	cmd.Flags().StringVar(&ref, "ref", "", "Ref for access check")
	cmd.Flags().StringVar(&permission, "permission", "", "Permission for access check")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_access_result")
	return cmd
}

func newProjectsGCCmd(env *Env) *cobra.Command {
	var aggressive bool
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "gc <project>",
		Short: "Run git garbage collection on a project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			out, err := client.RunProjectGC(cmd.Context(), args[0], aggressive, true)
			if err != nil {
				return err
			}
			emitMapResult(env, jsonOut, xmlOut, "project_gc_result", "result", out)
			return nil
		},
	}
	cmd.Flags().BoolVar(&aggressive, "aggressive", false, "Run aggressive GC")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_gc_result")
	return cmd
}

func newProjectsIndexCmd(env *Env) *cobra.Command {
	var changes, async bool
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "index <project>",
		Short: "Index a project or its changes",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			project := args[0]
			if changes {
				err = client.IndexProjectChanges(cmd.Context(), project)
			} else {
				err = client.IndexProject(cmd.Context(), project, async)
			}
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{"indexed": true})
			case xmlOut:
				projectsSuccessXML(env, "project_index_result", func() {
					env.println("  <indexed>true</indexed>")
				})
			default:
				env.println("Indexing scheduled")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&changes, "changes", false, "Reindex all changes in the project")
	cmd.Flags().BoolVar(&async, "async", false, "Run project index asynchronously")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_index_result")
	return cmd
}

func newProjectsBanCmd(env *Env) *cobra.Command {
	var reason string
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "ban <project> <commit>...",
		Short: "Ban commits in a project",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			project := args[0]
			commits := args[1:]
			out, err := client.BanCommits(cmd.Context(), project, commits, reason)
			if err != nil {
				return err
			}
			emitMapResult(env, jsonOut, xmlOut, "project_ban_result", "result", out)
			return nil
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "Reason for the ban")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_ban_result")
	return cmd
}

func newProjectsStatsCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "stats <project>",
		Short: "Show git statistics for a project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			stats, err := client.GetProjectStatistics(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			emitMapResult(env, jsonOut, xmlOut, "project_stats_result", "statistics", stats)
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_stats_result")
	return cmd
}

func newProjectsBranchesCmd(env *Env) *cobra.Command {
	cmd := &cobra.Command{Use: "branches", Short: "Manage project branches"}
	cmd.AddCommand(
		newProjectsBranchesListCmd(env),
		newProjectsBranchesGetCmd(env),
		newProjectsBranchesCreateCmd(env),
		newProjectsBranchesDeleteCmd(env),
		newProjectsBranchesReflogCmd(env),
		newProjectsBranchesCatCmd(env),
		newProjectsBranchesMergeableCmd(env),
	)
	return cmd
}

func newProjectsBranchesListCmd(env *Env) *cobra.Command {
	var limit, start int
	var substr, regex string
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "list <project>",
		Short: "List branches",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			branches, err := client.ListBranches(cmd.Context(), args[0], limit, start, substr, regex)
			if err != nil {
				return err
			}
			emitListResult(env, jsonOut, xmlOut, "project_branches_result", "branches", branchMaps(branches))
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 0, "Maximum results")
	cmd.Flags().IntVar(&start, "start", 0, "Start index")
	cmd.Flags().StringVar(&substr, "substr", "", "Substring filter")
	cmd.Flags().StringVar(&regex, "regex", "", "Regex filter")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_branches_result")
	return cmd
}

func newProjectsBranchesGetCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "get <project> <branch>",
		Short: "Get branch metadata",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			br, err := client.GetBranch(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			m := branchMaps([]gerrit.BranchInfo{*br})[0]
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{"branch": m})
			case xmlOut:
				projectsSuccessXML(env, "project_branch_result", func() {
					env.println("  <branch>")
					writeMapXML(env, "    ", m)
					env.println("  </branch>")
				})
			default:
				env.printf("%s %s\n", br.Ref, br.Revision)
			}
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_branch_result")
	return cmd
}

func newProjectsBranchesCreateCmd(env *Env) *cobra.Command {
	var revision string
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "create <project> <branch>",
		Short: "Create a branch",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if revision == "" {
				return apperr.New(apperr.KindUsage, "--revision is required")
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			br, err := client.CreateBranch(cmd.Context(), args[0], args[1], revision)
			if err != nil {
				return err
			}
			m := branchMaps([]gerrit.BranchInfo{*br})[0]
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{"branch": m})
			case xmlOut:
				projectsSuccessXML(env, "project_branch_create_result", func() {
					env.println("  <branch>")
					writeMapXML(env, "    ", m)
					env.println("  </branch>")
				})
			default:
				env.printf("Created %s\n", br.Ref)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&revision, "revision", "", "Revision to branch from")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_branch_create_result")
	return cmd
}

func newProjectsBranchesDeleteCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "delete <project> <branch>",
		Short: "Delete a branch",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.DeleteBranch(cmd.Context(), args[0], args[1]); err != nil {
				return err
			}
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{"deleted": true})
			case xmlOut:
				projectsSuccessXML(env, "project_branch_delete_result", func() {
					env.println("  <deleted>true</deleted>")
				})
			default:
				env.println("Deleted")
			}
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_branch_delete_result")
	return cmd
}

func newProjectsBranchesReflogCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "reflog <project> <branch>",
		Short: "Show branch reflog",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			entries, err := client.GetBranchReflog(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			items := entries
			if items == nil {
				items = []map[string]any{}
			}
			emitListResult(env, jsonOut, xmlOut, "project_branch_reflog_result", "entries", items)
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_branch_reflog_result")
	return cmd
}

func newProjectsBranchesCatCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "cat <project> <branch> <file>",
		Short: "Show file content at branch tip",
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			content, err := client.GetBranchFileContent(cmd.Context(), args[0], args[1], args[2])
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{
					"project": args[0], "branch": args[1], "file": args[2],
					"content": string(content),
				})
			case xmlOut:
				projectsSuccessXML(env, "project_branch_cat_result", func() {
					env.printf("  <file>%s</file>\n", output.CDATA(args[2]))
					env.printf("  <content>%s</content>\n", output.CDATA(string(content)))
				})
			default:
				_, _ = io.WriteString(env.Stdout, string(content))
			}
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_branch_cat_result")
	return cmd
}

func newProjectsBranchesMergeableCmd(env *Env) *cobra.Command {
	var source, strategy string
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "mergeable <project> <branch>",
		Short: "Check branch mergeability",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if source == "" {
				return apperr.New(apperr.KindUsage, "--source is required")
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			info, err := client.GetBranchMergeable(cmd.Context(), args[0], args[1], source, strategy)
			if err != nil {
				return err
			}
			m := map[string]any{"mergeable": info.Mergeable}
			if len(info.Conflicts) > 0 {
				m["conflicts"] = info.Conflicts
			}
			emitMapResult(env, jsonOut, xmlOut, "project_branch_mergeable_result", "mergeable", m)
			return nil
		},
	}
	cmd.Flags().StringVar(&source, "source", "", "Source ref to merge from")
	cmd.Flags().StringVar(&strategy, "strategy", "", "Merge strategy")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_branch_mergeable_result")
	return cmd
}

func newProjectsTagsCmd(env *Env) *cobra.Command {
	cmd := &cobra.Command{Use: "tags", Short: "Manage project tags"}
	cmd.AddCommand(
		newProjectsTagsListCmd(env),
		newProjectsTagsGetCmd(env),
		newProjectsTagsCreateCmd(env),
		newProjectsTagsDeleteCmd(env),
	)
	return cmd
}

func newProjectsTagsListCmd(env *Env) *cobra.Command {
	var limit, start int
	var substr, regex string
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "list <project>",
		Short: "List tags",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			tags, err := client.ListTags(cmd.Context(), args[0], limit, start, substr, regex)
			if err != nil {
				return err
			}
			emitListResult(env, jsonOut, xmlOut, "project_tags_result", "tags", tagMaps(tags))
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 0, "Maximum results")
	cmd.Flags().IntVar(&start, "start", 0, "Start index")
	cmd.Flags().StringVar(&substr, "substr", "", "Substring filter")
	cmd.Flags().StringVar(&regex, "regex", "", "Regex filter")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_tags_result")
	return cmd
}

func newProjectsTagsGetCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "get <project> <tag>",
		Short: "Get tag metadata",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			tag, err := client.GetTag(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			m := tagMaps([]gerrit.TagInfo{*tag})[0]
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{"tag": m})
			case xmlOut:
				projectsSuccessXML(env, "project_tag_result", func() {
					env.println("  <tag>")
					writeMapXML(env, "    ", m)
					env.println("  </tag>")
				})
			default:
				env.printf("%s %s\n", tag.Ref, tag.Revision)
			}
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_tag_result")
	return cmd
}

func newProjectsTagsCreateCmd(env *Env) *cobra.Command {
	var revision, message string
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "create <project> <tag>",
		Short: "Create a tag",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if revision == "" {
				return apperr.New(apperr.KindUsage, "--revision is required")
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			tag, err := client.CreateTag(cmd.Context(), args[0], args[1], revision, message)
			if err != nil {
				return err
			}
			m := tagMaps([]gerrit.TagInfo{*tag})[0]
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{"tag": m})
			case xmlOut:
				projectsSuccessXML(env, "project_tag_create_result", func() {
					env.println("  <tag>")
					writeMapXML(env, "    ", m)
					env.println("  </tag>")
				})
			default:
				env.printf("Created %s\n", tag.Ref)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&revision, "revision", "", "Revision to tag")
	cmd.Flags().StringVarP(&message, "message", "m", "", "Annotated tag message")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_tag_create_result")
	return cmd
}

func newProjectsTagsDeleteCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "delete <project> <tag>",
		Short: "Delete a tag",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.DeleteTag(cmd.Context(), args[0], args[1]); err != nil {
				return err
			}
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{"deleted": true})
			case xmlOut:
				projectsSuccessXML(env, "project_tag_delete_result", func() {
					env.println("  <deleted>true</deleted>")
				})
			default:
				env.println("Deleted")
			}
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_tag_delete_result")
	return cmd
}

func newProjectsCommitsCmd(env *Env) *cobra.Command {
	cmd := &cobra.Command{Use: "commits", Short: "Inspect and cherry-pick project commits"}
	cmd.AddCommand(
		newProjectsCommitsGetCmd(env),
		newProjectsCommitsInCmd(env),
		newProjectsCommitsFilesCmd(env),
		newProjectsCommitsCatCmd(env),
		newProjectsCommitsCherryPickCmd(env),
	)
	return cmd
}

func newProjectsCommitsGetCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "get <project> <sha>",
		Short: "Get commit metadata",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			commit, err := client.GetCommit(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			m := map[string]any{"commit": commit.Commit, "subject": commit.Subject}
			if commit.Message != "" {
				m["message"] = commit.Message
			}
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{"commit_info": m})
			case xmlOut:
				projectsSuccessXML(env, "project_commit_result", func() {
					env.println("  <commit_info>")
					writeMapXML(env, "    ", m)
					env.println("  </commit_info>")
				})
			default:
				env.printf("%s %s\n", commit.Commit, commit.Subject)
			}
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_commit_result")
	return cmd
}

func newProjectsCommitsInCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "in <project> <sha>",
		Short: "List refs containing a commit",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			out, err := client.GetCommitIncludedIn(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			emitMapResult(env, jsonOut, xmlOut, "project_commit_in_result", "included_in", out)
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_commit_in_result")
	return cmd
}

func newProjectsCommitsFilesCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "files <project> <sha>",
		Short: "List files in a commit",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			files, err := client.GetCommitFiles(cmd.Context(), args[0], args[1], 0)
			if err != nil {
				return err
			}
			paths := make([]string, 0, len(files))
			for path := range files {
				paths = append(paths, path)
			}
			sort.Strings(paths)
			items := make([]map[string]any, 0, len(paths))
			for _, path := range paths {
				items = append(items, map[string]any{"path": path, "status": files[path].Status})
			}
			emitListResult(env, jsonOut, xmlOut, "project_commit_files_result", "files", items)
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_commit_files_result")
	return cmd
}

func newProjectsCommitsCatCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "cat <project> <sha> <file>",
		Short: "Show file content in a commit",
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			content, err := client.GetCommitFileContent(cmd.Context(), args[0], args[1], args[2])
			if err != nil {
				return err
			}
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{
					"project": args[0], "commit": args[1], "file": args[2],
					"content": string(content),
				})
			case xmlOut:
				projectsSuccessXML(env, "project_commit_cat_result", func() {
					env.printf("  <file>%s</file>\n", output.CDATA(args[2]))
					env.printf("  <content>%s</content>\n", output.CDATA(string(content)))
				})
			default:
				_, _ = io.WriteString(env.Stdout, string(content))
			}
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_commit_cat_result")
	return cmd
}

func newProjectsCommitsCherryPickCmd(env *Env) *cobra.Command {
	var branch, message string
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "cherry-pick <project> <sha>",
		Short: "Cherry-pick a commit onto a branch",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if branch == "" {
				return apperr.New(apperr.KindUsage, "--branch is required")
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			input := gerrit.CherryPickInput{Destination: branch, Message: message}
			ch, err := client.CherryPickCommit(cmd.Context(), args[0], args[1], input)
			if err != nil {
				return err
			}
			m := map[string]any{"number": ch.Number, "project": ch.Project}
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{"change": m})
			case xmlOut:
				projectsSuccessXML(env, "project_commit_cherry_pick_result", func() {
					env.println("  <change>")
					writeMapXML(env, "    ", m)
					env.println("  </change>")
				})
			default:
				env.printf("Change %d\n", ch.Number)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Destination branch")
	cmd.Flags().StringVarP(&message, "message", "m", "", "Cherry-pick commit message")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_commit_cherry_pick_result")
	return cmd
}

func newProjectsDashboardsCmd(env *Env) *cobra.Command {
	cmd := &cobra.Command{Use: "dashboards", Short: "Manage project dashboards"}
	cmd.AddCommand(
		newProjectsDashboardsListCmd(env),
		newProjectsDashboardsGetCmd(env),
		newProjectsDashboardsSetDefaultCmd(env),
		newProjectsDashboardsDeleteCmd(env),
	)
	return cmd
}

func newProjectsDashboardsListCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "list <project>",
		Short: "List dashboards",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			list, err := client.ListDashboards(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if list == nil {
				list = []map[string]any{}
			}
			emitListResult(env, jsonOut, xmlOut, "project_dashboards_result", "dashboards", list)
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_dashboards_result")
	return cmd
}

func newProjectsDashboardsGetCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "get <project> <id>",
		Short: "Get a dashboard",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			dash, err := client.GetDashboard(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			emitMapResult(env, jsonOut, xmlOut, "project_dashboard_result", "dashboard", dash)
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_dashboard_result")
	return cmd
}

func newProjectsDashboardsSetDefaultCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "set-default <project> <id>",
		Short: "Set the default dashboard",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			out, err := client.SetDefaultDashboard(cmd.Context(), args[0], args[1], false)
			if err != nil {
				return err
			}
			emitMapResult(env, jsonOut, xmlOut, "project_dashboard_default_result", "dashboard", out)
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_dashboard_default_result")
	return cmd
}

func newProjectsDashboardsDeleteCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "delete <project> <id>",
		Short: "Delete a dashboard",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.DeleteDashboard(cmd.Context(), args[0], args[1]); err != nil {
				return err
			}
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{"deleted": true})
			case xmlOut:
				projectsSuccessXML(env, "project_dashboard_delete_result", func() {
					env.println("  <deleted>true</deleted>")
				})
			default:
				env.println("Deleted")
			}
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_dashboard_delete_result")
	return cmd
}

func newProjectsLabelsCmd(env *Env) *cobra.Command {
	cmd := &cobra.Command{Use: "labels", Short: "Manage project label definitions"}
	cmd.AddCommand(
		newProjectsLabelsListCmd(env),
		newProjectsLabelsGetCmd(env),
		newProjectsLabelsCreateCmd(env),
		newProjectsLabelsSetCmd(env),
		newProjectsLabelsDeleteCmd(env),
	)
	return cmd
}

func newProjectsLabelsListCmd(env *Env) *cobra.Command {
	var inherited bool
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "list <project>",
		Short: "List project labels",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			labels, err := client.ListProjectLabels(cmd.Context(), args[0], inherited)
			if err != nil {
				return err
			}
			if labels == nil {
				labels = []map[string]any{}
			}
			emitListResult(env, jsonOut, xmlOut, "project_labels_result", "labels", labels)
			return nil
		},
	}
	cmd.Flags().BoolVar(&inherited, "inherited", false, "Include inherited labels")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_labels_result")
	return cmd
}

func newProjectsLabelsGetCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "get <project> <name>",
		Short: "Get a project label",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			label, err := client.GetProjectLabel(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			emitMapResult(env, jsonOut, xmlOut, "project_label_result", "label", label)
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_label_result")
	return cmd
}

func labelInputCmd(env *Env, use, short, xmlTag string, fn func(ctx context.Context, client *gerrit.Client, project, name string, input map[string]any) (map[string]any, error)) *cobra.Command {
	var inputJSON string
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			in, err := readJSONFlag(inputJSON)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			out, err := fn(cmd.Context(), client, args[0], args[1], in)
			if err != nil {
				return err
			}
			emitMapResult(env, jsonOut, xmlOut, xmlTag, "label", out)
			return nil
		},
	}
	cmd.Flags().StringVar(&inputJSON, "input", "", "JSON label definition")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, xmlTag)
	return cmd
}

func newProjectsLabelsCreateCmd(env *Env) *cobra.Command {
	return labelInputCmd(env, "create <project> <name>", "Create a project label", "project_label_create_result",
		func(ctx context.Context, client *gerrit.Client, project, name string, input map[string]any) (map[string]any, error) {
			return client.CreateProjectLabel(ctx, project, name, input)
		})
}

func newProjectsLabelsSetCmd(env *Env) *cobra.Command {
	return labelInputCmd(env, "set <project> <name>", "Update a project label", "project_label_set_result",
		func(ctx context.Context, client *gerrit.Client, project, name string, input map[string]any) (map[string]any, error) {
			return client.SetProjectLabel(ctx, project, name, input)
		})
}

func newProjectsLabelsDeleteCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "delete <project> <name>",
		Short: "Delete a project label",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.DeleteProjectLabel(cmd.Context(), args[0], args[1]); err != nil {
				return err
			}
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{"deleted": true})
			case xmlOut:
				projectsSuccessXML(env, "project_label_delete_result", func() {
					env.println("  <deleted>true</deleted>")
				})
			default:
				env.println("Deleted")
			}
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_label_delete_result")
	return cmd
}

func newProjectsSubmitRequirementsCmd(env *Env) *cobra.Command {
	cmd := &cobra.Command{Use: "submit-requirements", Short: "Manage project submit requirements"}
	cmd.AddCommand(
		newProjectsSubmitReqListCmd(env),
		newProjectsSubmitReqGetCmd(env),
		newProjectsSubmitReqCreateCmd(env),
		newProjectsSubmitReqSetCmd(env),
		newProjectsSubmitReqDeleteCmd(env),
	)
	return cmd
}

func newProjectsSubmitReqListCmd(env *Env) *cobra.Command {
	var inherited bool
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "list <project>",
		Short: "List submit requirements",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			list, err := client.ListProjectSubmitRequirements(cmd.Context(), args[0], inherited)
			if err != nil {
				return err
			}
			if list == nil {
				list = []map[string]any{}
			}
			emitListResult(env, jsonOut, xmlOut, "project_submit_requirements_result", "submit_requirements", list)
			return nil
		},
	}
	cmd.Flags().BoolVar(&inherited, "inherited", false, "Include inherited requirements")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_submit_requirements_result")
	return cmd
}

func newProjectsSubmitReqGetCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "get <project> <name>",
		Short: "Get a submit requirement",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			req, err := client.GetProjectSubmitRequirement(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			emitMapResult(env, jsonOut, xmlOut, "project_submit_requirement_result", "submit_requirement", req)
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_submit_requirement_result")
	return cmd
}

func submitReqInputCmd(env *Env, use, short, xmlTag string, fn func(ctx context.Context, client *gerrit.Client, project, name string, input map[string]any) (map[string]any, error)) *cobra.Command {
	var inputJSON string
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			in, err := readJSONFlag(inputJSON)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			out, err := fn(cmd.Context(), client, args[0], args[1], in)
			if err != nil {
				return err
			}
			emitMapResult(env, jsonOut, xmlOut, xmlTag, "submit_requirement", out)
			return nil
		},
	}
	cmd.Flags().StringVar(&inputJSON, "input", "", "JSON submit requirement definition")
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, xmlTag)
	return cmd
}

func newProjectsSubmitReqCreateCmd(env *Env) *cobra.Command {
	return submitReqInputCmd(env, "create <project> <name>", "Create a submit requirement", "project_submit_requirement_create_result",
		func(ctx context.Context, client *gerrit.Client, project, name string, input map[string]any) (map[string]any, error) {
			return client.CreateProjectSubmitRequirement(ctx, project, name, input)
		})
}

func newProjectsSubmitReqSetCmd(env *Env) *cobra.Command {
	return submitReqInputCmd(env, "set <project> <name>", "Update a submit requirement", "project_submit_requirement_set_result",
		func(ctx context.Context, client *gerrit.Client, project, name string, input map[string]any) (map[string]any, error) {
			return client.UpdateProjectSubmitRequirement(ctx, project, name, input)
		})
}

func newProjectsSubmitReqDeleteCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "delete <project> <name>",
		Short: "Delete a submit requirement",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.DeleteProjectSubmitRequirement(cmd.Context(), args[0], args[1]); err != nil {
				return err
			}
			switch {
			case jsonOut:
				projectsSuccessJSON(env, map[string]any{"deleted": true})
			case xmlOut:
				projectsSuccessXML(env, "project_submit_requirement_delete_result", func() {
					env.println("  <deleted>true</deleted>")
				})
			default:
				env.println("Deleted")
			}
			return nil
		},
	}
	addProjectsFormatFlags(cmd, &jsonOut, &xmlOut)
	setXMLTag(cmd, "project_submit_requirement_delete_result")
	return cmd
}
