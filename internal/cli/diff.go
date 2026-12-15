package cli

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

func newDiffCmd(env *Env) *cobra.Command {
	var (
		file      string
		filesOnly bool
		format    string
		patchset  int
		base      string
		jsonOut   bool
		xmlOut    bool
	)

	cmd := &cobra.Command{
		Use:   "diff [change-id]",
		Short: "Get diff for a change (auto-detects from HEAD if omitted)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("patchset") && patchset <= 0 {
				return apperr.New(apperr.KindUsage, "--patchset must be a positive integer")
			}
			if cmd.Flags().Changed("base") && strings.TrimSpace(base) == "" {
				return apperr.New(apperr.KindUsage, "--base must not be empty")
			}
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			if format != "" && format != "unified" && format != "json" && format != "files" {
				return apperr.New(apperr.KindUsage, "Invalid --format %q: must be unified, json, or files", format)
			}
			arg := ""
			if len(args) > 0 {
				arg = args[0]
			}
			changeID, err := env.resolveChangeID(cmd.Context(), arg)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}

			rev := "current"
			if patchset > 0 {
				rev = strconv.Itoa(patchset)
			}

			effectiveFmt := format
			if filesOnly {
				effectiveFmt = "files"
			}
			if effectiveFmt == "" {
				effectiveFmt = "unified"
			}

			// Mode: files list
			if effectiveFmt == "files" {
				filesMap, err := client.GetFilesWithBase(cmd.Context(), changeID, rev, base)
				if err != nil {
					return err
				}
				names := make([]string, 0, len(filesMap))
				for k := range filesMap {
					names = append(names, k)
				}
				sort.Strings(names)
				switch {
				case jsonOut:
					env.println(output.JSON(map[string]any{
						"status":    "success",
						"change_id": changeID,
						"files":     names,
					}))
				case xmlOut:
					env.println(output.XMLHeader)
					env.println("<diff_result>")
					env.println("  <status>success</status>")
					env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					env.println("  <files>")
					for _, f := range names {
						env.printf("    <file>%s</file>\n", output.EscapeXML(f))
					}
					env.println("  </files>")
					env.println("</diff_result>")
				default:
					env.println(output.FormatFilesList(env.outStyle(), names))
				}
				return nil
			}

			// Mode: single file diff
			if file != "" {
				fileDiff, err := client.GetFileDiff(cmd.Context(), changeID, file, rev, base)
				if err != nil {
					return err
				}
				if effectiveFmt == "json" {
					switch {
					case jsonOut:
						env.println(output.JSON(map[string]any{
							"status":    "success",
							"change_id": changeID,
							"content":   fileDiff,
						}))
					case xmlOut:
						env.println(output.XMLHeader)
						env.println("<diff_result>")
						env.println("  <status>success</status>")
						env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
						env.printf("  <content>%s</content>\n", output.CDATA(output.JSON(fileDiff)))
						env.println("</diff_result>")
					default:
						env.println(output.JSON(fileDiff))
					}
					return nil
				}
				unified := gerrit.ConvertToUnifiedDiff(fileDiff, file)
				renderStringDiff(env, changeID, unified, jsonOut, xmlOut)
				return nil
			}

			// Mode: format=json (files map)
			if effectiveFmt == "json" {
				filesMap, err := client.GetFilesWithBase(cmd.Context(), changeID, rev, base)
				if err != nil {
					return err
				}
				switch {
				case jsonOut:
					env.println(output.JSON(map[string]any{
						"status":    "success",
						"change_id": changeID,
						"content":   filesMap,
					}))
				case xmlOut:
					env.println(output.XMLHeader)
					env.println("<diff_result>")
					env.println("  <status>success</status>")
					env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					env.printf("  <content>%s</content>\n", output.CDATA(output.JSON(filesMap)))
					env.println("</diff_result>")
				default:
					env.println(output.JSON(filesMap))
				}
				return nil
			}

			// Mode: full unified patch
			if base != "" {
				filesMap, err := client.GetFilesWithBase(cmd.Context(), changeID, rev, base)
				if err != nil {
					return err
				}
				names := make([]string, 0, len(filesMap))
				for name := range filesMap {
					if !gerrit.IsMagicFile(name) {
						names = append(names, name)
					}
				}
				sort.Strings(names)
				diffs := make([]string, len(names))
				var (
					firstErr error
					errOnce  sync.Once
				)
				diffCtx, cancel := context.WithCancel(cmd.Context())
				defer cancel()
				sem := make(chan struct{}, 8)
				var wg sync.WaitGroup
			fetchLoop:
				for i, name := range names {
					select {
					case <-diffCtx.Done():
						break fetchLoop
					case sem <- struct{}{}:
					}
					wg.Add(1)
					go func(i int, name string) {
						defer wg.Done()
						defer func() { <-sem }()
						d, err := client.GetFileDiff(diffCtx, changeID, name, rev, base)
						if err != nil {
							errOnce.Do(func() { firstErr = err })
							cancel()
							return
						}
						diffs[i] = gerrit.ConvertToUnifiedDiff(d, name)
					}(i, name)
				}
				wg.Wait()
				if cmd.Context().Err() != nil {
					return cmd.Context().Err()
				}
				if firstErr != nil {
					return firstErr
				}
				renderStringDiff(env, changeID, strings.Join(diffs, "\n"), jsonOut, xmlOut)
				return nil
			}
			patch, err := client.GetPatch(cmd.Context(), changeID, rev)
			if err != nil {
				return err
			}
			renderStringDiff(env, changeID, patch, jsonOut, xmlOut)
			return nil
		},
	}

	cmd.Flags().StringVar(&file, "file", "", "Specific file to diff")
	cmd.Flags().BoolVar(&filesOnly, "files-only", false, "List changed files only")
	cmd.Flags().StringVar(&format, "format", "", "Output format (unified, json, files)")
	cmd.Flags().IntVar(&patchset, "patchset", 0, "Specific patchset number")
	cmd.Flags().StringVar(&base, "base", "", "Base patchset to diff against (inter-patchset diff)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "diff_result")
	return cmd
}

func renderStringDiff(env *Env, changeID, content string, jsonOut, xmlOut bool) {
	switch {
	case jsonOut:
		env.println(output.JSON(map[string]any{
			"status":    "success",
			"change_id": changeID,
			"content":   content,
		}))
	case xmlOut:
		env.println(output.XMLHeader)
		env.println("<diff_result>")
		env.println("  <status>success</status>")
		env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
		env.printf("  <content>%s</content>\n", output.CDATA(content))
		env.println("</diff_result>")
	default:
		env.println(output.FormatDiffPretty(env.outStyle(), content))
	}
}
