package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

var apiMethods = map[string]bool{
	http.MethodGet:    true,
	http.MethodPost:   true,
	http.MethodPut:    true,
	http.MethodDelete: true,
	http.MethodHead:   true,
	http.MethodPatch:  true,
}

func newAPICmd(env *Env) *cobra.Command {
	var (
		methodFlag  string
		data        string
		contentType string
		queries     []string
		rawOut      bool
		anonymous   bool
		jsonOut     bool
		xmlOut      bool
	)
	cmd := &cobra.Command{
		Use:   "api [method] <path>",
		Short: "Send a request to any Gerrit REST endpoint",
		Long: `Send a request to any Gerrit REST endpoint.

Paths are authenticated under /a/ unless --anonymous is set. The method
defaults to GET. Pass the method with -X or as the first argument.

Use -d with inline data, @file, or @- (stdin) for a request body.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			method, path, err := resolveAPIMethodAndPath(args, methodFlag)
			if err != nil {
				return err
			}
			path, err = apiPathWithQuery(path, queries)
			if err != nil {
				return err
			}
			reqBody, err := readAPIBody(cmd.Context(), env, data, cmd.Flags().Changed("data"))
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			raw, err := client.DoRawAPI(cmd.Context(), method, path, contentType, reqBody, !anonymous)
			if err != nil {
				return err
			}
			body := string(raw)
			if !rawOut {
				body = string(gerrit.StripXSSI(raw))
			}
			text := apiText(body, rawOut)
			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status":   "success",
					"method":   method,
					"path":     path,
					"response": apiResponseValue(body, rawOut),
				}))
			case xmlOut:
				return writeXMLDoc(env, "api_result", map[string]any{
					"status":   "success",
					"method":   method,
					"path":     path,
					"response": text,
				})
			default:
				if text == "" {
					return nil
				}
				if rawOut {
					env.printf("%s", text)
				} else {
					env.println(text)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&methodFlag, "method", "X", "", "HTTP method (GET, POST, PUT, DELETE, HEAD, PATCH)")
	cmd.Flags().StringVarP(&data, "data", "d", "", "Request body: inline text, @file, or @- for stdin")
	cmd.Flags().StringVar(&contentType, "content-type", "application/json", "Content-Type for the request body")
	cmd.Flags().StringArrayVarP(&queries, "query", "q", nil, "Query parameter as key=value (repeatable)")
	cmd.Flags().BoolVar(&rawOut, "raw", false, "Print the response unchanged: keep the XSSI prefix and skip pretty-printing")
	cmd.Flags().BoolVar(&anonymous, "anonymous", false, "Skip authentication and the /a/ prefix")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output")
	setXMLTag(cmd, "api_result")
	return cmd
}

func resolveAPIMethodAndPath(args []string, methodFlag string) (string, string, error) {
	method := http.MethodGet
	path := args[0]
	switch {
	case len(args) == 2 && methodFlag != "":
		return "", "", apperr.New(apperr.KindUsage, "Use either -X or a method argument, not both")
	case len(args) == 2:
		method, path = args[0], args[1]
	case methodFlag != "":
		method = methodFlag
	}
	method = strings.ToUpper(strings.TrimSpace(method))
	if !apiMethods[method] {
		return "", "", apperr.New(apperr.KindUsage, "Unsupported HTTP method %q (use GET, POST, PUT, DELETE, HEAD, or PATCH)", method)
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return "", "", apperr.New(apperr.KindUsage, "Path is required")
	}
	return method, path, nil
}

func apiPathWithQuery(path string, queries []string) (string, error) {
	if len(queries) == 0 {
		return path, nil
	}
	q := neturl.Values{}
	for _, kv := range queries {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return "", apperr.New(apperr.KindUsage, "Query must be key=value: %q", kv)
		}
		q.Add(k, v)
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + q.Encode(), nil
}

func readAPIBody(ctx context.Context, env *Env, data string, set bool) ([]byte, error) {
	if !set {
		return nil, nil
	}
	switch {
	case data == "@-":
		s, ok, err := env.readPipedStdin(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, apperr.New(apperr.KindUsage, "-d @- needs data piped on stdin")
		}
		return []byte(s), nil
	case strings.HasPrefix(data, "@"):
		p := data[1:]
		if !filepath.IsAbs(p) && env.WorkDir != "" {
			p = filepath.Join(env.WorkDir, p)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, apperr.Wrap(apperr.KindUsage, err, "Failed to read --data file %s: %v", p, err)
		}
		return b, nil
	default:
		return []byte(data), nil
	}
}

// apiText returns the response as printed to a human: pretty JSON when valid, else trimmed text.
func apiText(body string, rawOut bool) string {
	if rawOut {
		return body
	}
	trimmed := strings.TrimSpace(body)
	var buf bytes.Buffer
	if trimmed != "" && json.Indent(&buf, []byte(trimmed), "", "  ") == nil {
		return buf.String()
	}
	return trimmed
}

func apiResponseValue(body string, rawOut bool) any {
	if rawOut {
		return body
	}
	trimmed := strings.TrimSpace(body)
	if !json.Valid([]byte(trimmed)) {
		return trimmed
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var v any
	_ = dec.Decode(&v)
	return v
}

func newAccessCmd(env *Env) *cobra.Command {
	var (
		projects []string
		jsonOut  bool
		xmlOut   bool
	)
	cmd := &cobra.Command{
		Use:   "access",
		Short: "Show access rights for one or more projects",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if len(projects) == 0 {
				return apperr.New(apperr.KindUsage, "At least one --project is required")
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			access, err := client.ListAccessRights(cmd.Context(), projects)
			if err != nil {
				return err
			}
			items := make([]accessItem, 0, len(access))
			for _, name := range sortedMapKeys(access) {
				items = append(items, accessItem{Name: name, ProjectAccessInfo: access[name]})
			}
			return emitAdmin(env, "access_result", jsonOut, xmlOut, map[string]any{
				"status":   "success",
				"count":    len(items),
				"projects": items,
			}, func() { renderAccessHuman(env, items) })
		},
	}
	cmd.Flags().StringSliceVarP(&projects, "project", "p", nil, "Project name (repeatable)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output")
	setXMLTag(cmd, "access_result")
	return cmd
}

type accessItem struct {
	Name string `json:"name"`
	gerrit.ProjectAccessInfo
}

func renderAccessHuman(env *Env, items []accessItem) {
	if len(items) == 0 {
		env.println("No access information found")
		return
	}
	for _, it := range items {
		env.printf("%s\n", it.Name)
		env.printf("  owner: %s  upload: %s  add: %s\n", yesNo(it.IsOwner), yesNo(it.CanUpload), yesNo(it.CanAdd))
		if it.Revision != "" {
			env.printf("  revision: %s\n", it.Revision)
		}
		if it.InheritsFrom != nil {
			env.printf("  inherits from: %s\n", it.InheritsFrom.Name)
		}
		for _, ref := range sortedMapKeys(it.Local) {
			env.printf("  %s\n", ref)
			section := it.Local[ref]
			for _, perm := range sortedMapKeys(section.Permissions) {
				p := section.Permissions[perm]
				for _, grp := range sortedMapKeys(p.Rules) {
					r := p.Rules[grp]
					env.printf("    %s %s %s", perm, r.Action, groupLabel(it.Groups, grp))
					if r.Min != 0 || r.Max != 0 {
						env.printf(" [%d..%d]", r.Min, r.Max)
					}
					env.println("")
				}
			}
		}
	}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func groupLabel(groups map[string]gerrit.GroupInfo, id string) string {
	if g, ok := groups[id]; ok && g.Name != "" {
		return g.Name
	}
	return id
}

func newConfigCmd(env *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect and manage the Gerrit server (admin)",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(
		newConfigInfoCmd(env),
		newConfigVersionCmd(env),
		newConfigSummaryCmd(env),
		newConfigCachesCmd(env),
		newConfigTasksCmd(env),
		newConfigTopMenusCmd(env),
		newConfigCapabilitiesCmd(env),
		newConfigCheckConsistencyCmd(env),
		newConfigReloadCmd(env),
		newConfigIndexChangesCmd(env),
	)
	return cmd
}

func newConfigInfoCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "info",
		Short: "Show server information",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			info, err := client.GetServerInfo(cmd.Context())
			if err != nil {
				return err
			}
			return emitAdmin(env, "server_info_result", jsonOut, xmlOut, map[string]any{"status": "success", "info": info}, func() {
				env.println(output.JSON(info))
			})
		},
	}
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "server_info_result")
	return cmd
}

func newConfigVersionCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Show the Gerrit server version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			version, err := client.ServerVersion(cmd.Context())
			if err != nil {
				return err
			}
			return emitAdmin(env, "server_version_result", jsonOut, xmlOut, map[string]any{"status": "success", "version": version}, func() {
				env.println(version)
			})
		},
	}
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "server_version_result")
	return cmd
}

func newConfigSummaryCmd(env *Env) *cobra.Command {
	var (
		jvm     bool
		gc      bool
		jsonOut bool
		xmlOut  bool
	)
	cmd := &cobra.Command{
		Use:   "summary",
		Short: "Show the server summary",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			summary, err := client.GetServerSummary(cmd.Context(), jvm, gc)
			if err != nil {
				return err
			}
			return emitAdmin(env, "server_summary_result", jsonOut, xmlOut, map[string]any{"status": "success", "summary": summary}, func() {
				env.println(output.JSON(summary))
			})
		},
	}
	cmd.Flags().BoolVar(&jvm, "jvm", false, "Include JVM details")
	cmd.Flags().BoolVar(&gc, "gc", false, "Include garbage collection details")
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "server_summary_result")
	return cmd
}

func newConfigCachesCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "caches",
		Short: "List, inspect, and flush server caches",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			caches, err := client.ListCaches(cmd.Context())
			if err != nil {
				return err
			}
			return emitAdmin(env, "caches_result", jsonOut, xmlOut, map[string]any{
				"status": "success",
				"count":  len(caches),
				"caches": caches,
			}, func() {
				for _, c := range caches {
					env.printf("%-32s %s\n", c.Name, c.Type)
				}
			})
		},
	}
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "caches_result")
	cmd.AddCommand(newConfigCacheGetCmd(env), newConfigCacheFlushCmd(env))
	return cmd
}

func newConfigCacheGetCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "get <name>",
		Short: "Show one server cache",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			cache, err := client.GetCache(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return emitAdmin(env, "cache_result", jsonOut, xmlOut, map[string]any{"status": "success", "cache": cache}, func() {
				env.println(output.JSON(cache))
			})
		},
	}
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "cache_result")
	return cmd
}

func newConfigCacheFlushCmd(env *Env) *cobra.Command {
	var (
		all     bool
		jsonOut bool
		xmlOut  bool
	)
	cmd := &cobra.Command{
		Use:   "flush [name]",
		Short: "Flush one server cache, or all with --all",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if all && len(args) > 0 {
				return apperr.New(apperr.KindUsage, "Use either a cache name or --all, not both")
			}
			if !all && len(args) == 0 {
				return apperr.New(apperr.KindUsage, "Provide a cache name or --all")
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			target := "all"
			if all {
				err = client.FlushAllCaches(cmd.Context())
			} else {
				target = args[0]
				err = client.FlushCache(cmd.Context(), target)
			}
			if err != nil {
				return err
			}
			return emitAdmin(env, "cache_flush_result", jsonOut, xmlOut, map[string]any{"status": "success", "flushed": target}, func() {
				if all {
					env.println("✓ Flushed all caches")
					return
				}
				env.printf("✓ Flushed cache %s\n", target)
			})
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "Flush all caches")
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "cache_flush_result")
	return cmd
}

func newConfigTasksCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "tasks",
		Short: "List, inspect, and delete background tasks",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			tasks, err := client.ListTasks(cmd.Context())
			if err != nil {
				return err
			}
			return emitAdmin(env, "tasks_result", jsonOut, xmlOut, map[string]any{
				"status": "success",
				"count":  len(tasks),
				"tasks":  tasks,
			}, func() {
				for _, t := range tasks {
					env.printf("%-16s %-24s %-24s %s\n", t.ID, t.Command, t.ProjectName, t.StartTime)
				}
			})
		},
	}
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "tasks_result")
	cmd.AddCommand(newConfigTaskGetCmd(env), newConfigTaskDeleteCmd(env))
	return cmd
}

func newConfigTaskGetCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "get <id>",
		Short: "Show one background task",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			task, err := client.GetTask(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return emitAdmin(env, "task_result", jsonOut, xmlOut, map[string]any{"status": "success", "task": task}, func() {
				env.println(output.JSON(task))
			})
		},
	}
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "task_result")
	return cmd
}

func newConfigTaskDeleteCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Kill a background task",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.DeleteTask(cmd.Context(), args[0]); err != nil {
				return err
			}
			return emitAdmin(env, "task_delete_result", jsonOut, xmlOut, map[string]any{"status": "success", "deleted": args[0]}, func() {
				env.printf("✓ Deleted task %s\n", args[0])
			})
		},
	}
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "task_delete_result")
	return cmd
}

func newConfigTopMenusCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "top-menus",
		Short: "List top menu entries shown in the Gerrit UI",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			menus, err := client.GetTopMenus(cmd.Context())
			if err != nil {
				return err
			}
			return emitAdmin(env, "top_menus_result", jsonOut, xmlOut, map[string]any{
				"status": "success",
				"count":  len(menus),
				"menus":  menus,
			}, func() {
				for _, m := range menus {
					env.println(m.Name)
					for _, it := range m.Items {
						env.printf("  %-24s %s\n", it.Name, it.URL)
					}
				}
			})
		},
	}
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "top_menus_result")
	return cmd
}

func newConfigCapabilitiesCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "capabilities",
		Short: "List global capabilities",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			caps, err := client.ListCapabilities(cmd.Context())
			if err != nil {
				return err
			}
			return emitAdmin(env, "capabilities_result", jsonOut, xmlOut, map[string]any{"status": "success", "capabilities": caps}, func() {
				env.println(output.JSON(caps))
			})
		},
	}
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "capabilities_result")
	return cmd
}

func newConfigCheckConsistencyCmd(env *Env) *cobra.Command {
	var (
		accounts    bool
		externalIDs bool
		changes     bool
		fix         bool
		jsonOut     bool
		xmlOut      bool
	)
	cmd := &cobra.Command{
		Use:   "check-consistency",
		Short: "Check accounts, external IDs, or changes for consistency problems",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if !accounts && !externalIDs && !changes {
				return apperr.New(apperr.KindUsage, "Select at least one of --accounts, --external-ids, or --changes")
			}
			if fix && !changes {
				return apperr.New(apperr.KindUsage, "--fix requires --changes")
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			res, err := client.CheckServerConsistency(cmd.Context(), gerrit.ConsistencyCheckInput{
				CheckAccounts:           accounts,
				CheckAccountExternalIDs: externalIDs,
				CheckChanges:            changes,
				Fix:                     fix,
			})
			if err != nil {
				return err
			}
			return emitAdmin(env, "consistency_check_result", jsonOut, xmlOut, map[string]any{
				"status":   "success",
				"count":    len(res.Problems),
				"problems": res.Problems,
			}, func() {
				if len(res.Problems) == 0 {
					env.println("No consistency problems found")
					return
				}
				for _, p := range res.Problems {
					env.printf("[%s] %s\n", p.Status, p.Message)
				}
			})
		},
	}
	cmd.Flags().BoolVar(&accounts, "accounts", false, "Check accounts")
	cmd.Flags().BoolVar(&externalIDs, "external-ids", false, "Check account external IDs")
	cmd.Flags().BoolVar(&changes, "changes", false, "Check changes")
	cmd.Flags().BoolVar(&fix, "fix", false, "Fix problems that the server can repair")
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "consistency_check_result")
	return cmd
}

func newConfigReloadCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "reload",
		Short: "Reload the server configuration",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.ReloadServerConfig(cmd.Context()); err != nil {
				return err
			}
			return emitAdmin(env, "server_reload_result", jsonOut, xmlOut, map[string]any{"status": "success", "reloaded": true}, func() {
				env.println("✓ Reloaded server configuration")
			})
		},
	}
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "server_reload_result")
	return cmd
}

func newConfigIndexChangesCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "index-changes <change>...",
		Short: "Reindex one or more changes",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			ids := make([]string, 0, len(args))
			for _, a := range args {
				ids = append(ids, gerrit.ExtractChangeNumber(a))
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			if err := client.IndexServerChanges(cmd.Context(), ids); err != nil {
				return err
			}
			return emitAdmin(env, "index_changes_result", jsonOut, xmlOut, map[string]any{"status": "success", "count": len(ids), "changes": ids}, func() {
				env.printf("✓ Reindexed %d change(s)\n", len(ids))
			})
		},
	}
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "index_changes_result")
	return cmd
}

func newPluginsCmd(env *Env) *cobra.Command {
	var (
		all     bool
		prefix  string
		substr  string
		regex   string
		limit   int
		start   int
		jsonOut bool
		xmlOut  bool
	)
	cmd := &cobra.Command{
		Use:   "plugins",
		Short: "List and manage Gerrit plugins",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			plugins, err := client.ListPlugins(cmd.Context(), all, prefix, substr, regex, limit, start)
			if err != nil {
				return err
			}
			return emitAdmin(env, "plugins_result", jsonOut, xmlOut, map[string]any{
				"status":  "success",
				"count":   len(plugins),
				"plugins": plugins,
			}, func() {
				for _, p := range plugins {
					env.printf("%-40s %-12s %s\n", p.ID, p.Version, p.Status)
				}
			})
		},
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "Include disabled plugins")
	cmd.Flags().StringVarP(&prefix, "prefix", "p", "", "Only plugins whose ID starts with this prefix")
	cmd.Flags().StringVarP(&substr, "substr", "s", "", "Only plugins whose ID contains this substring")
	cmd.Flags().StringVarP(&regex, "regex", "r", "", "Only plugins whose ID matches this regex")
	cmd.Flags().IntVarP(&limit, "limit", "n", 0, "Maximum number of plugins to return")
	cmd.Flags().IntVarP(&start, "start", "S", 0, "Skip this many plugins")
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "plugins_result")
	cmd.AddCommand(
		newPluginListCmd(env),
		newPluginStatusCmd(env),
		newPluginActionCmd(env, "enable", "Enable a plugin"),
		newPluginActionCmd(env, "disable", "Disable a plugin"),
		newPluginActionCmd(env, "reload", "Reload a plugin"),
	)
	return cmd
}

func newPluginListCmd(env *Env) *cobra.Command {
	var (
		all     bool
		prefix  string
		substr  string
		regex   string
		limit   int
		start   int
		jsonOut bool
		xmlOut  bool
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List installed Gerrit plugins",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			plugins, err := client.ListPlugins(cmd.Context(), all, prefix, substr, regex, limit, start)
			if err != nil {
				return err
			}
			return emitAdmin(env, "plugins_result", jsonOut, xmlOut, map[string]any{
				"status":  "success",
				"count":   len(plugins),
				"plugins": plugins,
			}, func() {
				for _, p := range plugins {
					env.printf("%-40s %-12s %s\n", p.ID, p.Version, p.Status)
				}
			})
		},
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "Include disabled plugins")
	cmd.Flags().StringVarP(&prefix, "prefix", "p", "", "Only plugins whose ID starts with this prefix")
	cmd.Flags().StringVarP(&substr, "substr", "s", "", "Only plugins whose ID contains this substring")
	cmd.Flags().StringVarP(&regex, "regex", "r", "", "Only plugins whose ID matches this regex")
	cmd.Flags().IntVarP(&limit, "limit", "n", 0, "Maximum number of plugins to return")
	cmd.Flags().IntVarP(&start, "start", "S", 0, "Skip this many plugins")
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "plugins_result")
	return cmd
}

func newPluginStatusCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "status <id>",
		Short: "Show one plugin's status",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			p, err := client.GetPluginStatus(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return emitAdmin(env, "plugin_status_result", jsonOut, xmlOut, map[string]any{"status": "success", "plugin": p}, func() {
				env.printf("%s %s %s\n", p.ID, p.Version, p.Status)
			})
		},
	}
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "plugin_status_result")
	return cmd
}

func newPluginActionCmd(env *Env, action, short string) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   action + " <id>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}
			p, err := runPluginAction(cmd, client, action, args[0])
			if err != nil {
				return err
			}
			return emitAdmin(env, "plugin_"+action+"_result", jsonOut, xmlOut, map[string]any{"status": "success", "action": action, "plugin": p}, func() {
				env.printf("✓ %s plugin %s (status: %s)\n", pastTense(action), p.ID, p.Status)
			})
		},
	}
	addAdminOutputFlags(cmd, &jsonOut, &xmlOut, "plugin_"+action+"_result")
	return cmd
}

func runPluginAction(cmd *cobra.Command, client *gerrit.Client, action, id string) (*gerrit.PluginInfo, error) {
	switch action {
	case "enable":
		return client.EnablePlugin(cmd.Context(), id)
	case "disable":
		return client.DisablePlugin(cmd.Context(), id)
	default:
		return client.ReloadPlugin(cmd.Context(), id)
	}
}

func pastTense(action string) string {
	switch action {
	case "enable":
		return "Enabled"
	case "disable":
		return "Disabled"
	default:
		return "Reloaded"
	}
}

func addAdminOutputFlags(cmd *cobra.Command, jsonOut, xmlOut *bool, tag string) {
	cmd.Flags().BoolVar(jsonOut, "json", false, "JSON output")
	cmd.Flags().BoolVar(xmlOut, "xml", false, "XML output")
	setXMLTag(cmd, tag)
}

// emitAdmin writes payload as JSON or XML, or calls human for the default text output.
func emitAdmin(env *Env, rootTag string, jsonOut, xmlOut bool, payload map[string]any, human func()) error {
	switch {
	case jsonOut:
		env.println(output.JSON(payload))
		return nil
	case xmlOut:
		return writeXMLDoc(env, rootTag, payload)
	default:
		human()
		return nil
	}
}

func writeXMLDoc(env *Env, rootTag string, payload any) error {
	tree, err := jsonTree(payload)
	if err != nil {
		return apperr.Wrap(apperr.KindInternal, err, "Failed to encode output: %v", err)
	}
	var sb strings.Builder
	writeXMLNode(&sb, rootTag, tree, "")
	env.println(output.XMLHeader)
	env.printf("%s", sb.String())
	return nil
}

// jsonTree round-trips v through JSON, keeping numbers as json.Number so XML shows them exactly.
func jsonTree(v any) (any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var tree any
	return tree, dec.Decode(&tree)
}

// writeXMLNode renders a decoded JSON value as indented XML. Object keys that
// are not valid XML names become <entry key="..."> elements.
func writeXMLNode(sb *strings.Builder, key string, v any, indent string) {
	tag, attrs := xmlElementHead(key)
	switch t := v.(type) {
	case nil:
		fmt.Fprintf(sb, "%s<%s%s />\n", indent, tag, attrs)
	case map[string]any:
		if len(t) == 0 {
			fmt.Fprintf(sb, "%s<%s%s />\n", indent, tag, attrs)
			return
		}
		fmt.Fprintf(sb, "%s<%s%s>\n", indent, tag, attrs)
		for _, k := range sortedKeysStatusFirst(t) {
			writeXMLNode(sb, k, t[k], indent+"  ")
		}
		fmt.Fprintf(sb, "%s</%s>\n", indent, tag)
	case []any:
		if len(t) == 0 {
			fmt.Fprintf(sb, "%s<%s%s />\n", indent, tag, attrs)
			return
		}
		fmt.Fprintf(sb, "%s<%s%s>\n", indent, tag, attrs)
		for _, item := range t {
			writeXMLNode(sb, "item", item, indent+"  ")
		}
		fmt.Fprintf(sb, "%s</%s>\n", indent, tag)
	case string:
		fmt.Fprintf(sb, "%s<%s%s>%s</%s>\n", indent, tag, attrs, xmlText(t), tag)
	default:
		fmt.Fprintf(sb, "%s<%s%s>%v</%s>\n", indent, tag, attrs, t, tag)
	}
}

func xmlElementHead(key string) (string, string) {
	if isXMLName(key) {
		return key, ""
	}
	return "entry", fmt.Sprintf(` key="%s"`, output.EscapeXML(key))
}

func isXMLName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r == '_' || unicode.IsLetter(r):
		case i > 0 && (unicode.IsDigit(r) || r == '-' || r == '.'):
		default:
			return false
		}
	}
	return true
}

func xmlText(s string) string {
	if strings.Contains(s, "\n") {
		return output.CDATA(s)
	}
	return output.EscapeXML(s)
}

func sortedKeysStatusFirst(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i] == "status" {
			return keys[j] != "status"
		}
		if keys[j] == "status" {
			return false
		}
		return keys[i] < keys[j]
	})
	return keys
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
