package cli

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

type repoStats struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type authorStats struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	Count int    `json:"count"`
}

type monthStats struct {
	Month string `json:"month"`
	Count int    `json:"count"`
}

type analyticsResult struct {
	TotalMerged int `json:"totalMerged"`
	DateRange   struct {
		Start string `json:"start"`
		End   string `json:"end"`
	} `json:"dateRange"`
	ByRepo   []repoStats   `json:"byRepo"`
	ByAuthor []authorStats `json:"byAuthor"`
	Timeline []monthStats  `json:"timeline"`
}

func newAnalyzeCmd(env *Env) *cobra.Command {
	var (
		startDate string
		endDate   string
		repo      string
		jsonOut   bool
		xmlOut    bool
		markdown  bool
		csvOut    bool
		outFile   string
	)
	cmd := &cobra.Command{
		Use:   "analyze",
		Short: "Show contribution analytics for merged changes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			now := env.now()
			if startDate == "" {
				startDate = fmt.Sprintf("%d-01-01", now.Year())
			}
			if endDate == "" {
				endDate = now.Format("2006-01-02")
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}

			isMachine := jsonOut || xmlOut || markdown || csvOut || outFile != ""
			if !isMachine {
				env.println(env.outStyle().Dim(fmt.Sprintf("Fetching merged changes from %s to %s...", startDate, endDate)))
			}

			changes, capped, err := client.FetchMergedChanges(cmd.Context(), gerrit.MergedChangesOptions{
				After:  startDate,
				Before: endDate,
				Repo:   repo,
			})
			if err != nil {
				return err
			}
			if capped {
				env.warnf("Warning: results capped at 500. Use --start-date to narrow the date range.\n")
			}

			res := buildAnalytics(changes, startDate, endDate)

			var rendered string
			switch {
			case jsonOut:
				rendered = output.JSON(res)
			case xmlOut:
				rendered = renderAnalyticsXML(res)
			case markdown:
				rendered = renderAnalyticsMarkdown(res)
			case csvOut:
				rendered = renderAnalyticsCSV(res)
			default:
				rendered = renderAnalyticsTerminal(env.outStyle(), res)
			}

			if outFile != "" {
				if err := os.WriteFile(outFile, []byte(rendered+"\n"), 0o644); err != nil { //nolint:gosec // user-requested report output file
					return apperr.Wrap(apperr.KindInternal, err, "Failed to write output file: %v", err)
				}
				env.println(env.outStyle().Green("✓ Output written to " + outFile))
				return nil
			}
			env.println(rendered)
			return nil
		},
	}
	cmd.Flags().StringVar(&startDate, "start-date", "", "Start date (YYYY-MM-DD, default: Jan 1 of current year)")
	cmd.Flags().StringVar(&endDate, "end-date", "", "End date (YYYY-MM-DD, default: today)")
	cmd.Flags().StringVar(&repo, "repo", "", "Filter by Gerrit project name")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output")
	cmd.Flags().BoolVar(&markdown, "markdown", false, "Markdown output")
	cmd.Flags().BoolVar(&csvOut, "csv", false, "CSV output")
	cmd.Flags().StringVar(&outFile, "output", "", "Write output to file")
	setXMLTag(cmd, "analyze_result")
	return cmd
}

func buildAnalytics(changes []gerrit.ChangeInfo, startDate, endDate string) analyticsResult {
	repoCounts := map[string]int{}
	authorMap := map[string]*authorStats{}
	monthCounts := map[string]int{}

	for _, c := range changes {
		repoCounts[c.Project]++
		if c.Owner != nil {
			key := c.Owner.Email
			if key == "" {
				key = c.Owner.Name
			}
			if key == "" {
				key = strconv.Itoa(c.Owner.AccountID)
			}
			st, ok := authorMap[key]
			if !ok {
				name := c.Owner.Name
				if name == "" {
					name = "Unknown"
				}
				st = &authorStats{Name: name, Email: c.Owner.Email}
				authorMap[key] = st
			}
			st.Count++
		}
		ts := c.Submitted
		if ts == "" {
			ts = c.Updated
		}
		if ts == "" {
			ts = c.Created
		}
		if len(ts) >= 7 {
			monthCounts[ts[:7]]++
		}
	}

	byRepo := make([]repoStats, 0, len(repoCounts))
	for name, cnt := range repoCounts {
		byRepo = append(byRepo, repoStats{Name: name, Count: cnt})
	}
	sort.Slice(byRepo, func(i, j int) bool {
		if byRepo[i].Count != byRepo[j].Count {
			return byRepo[i].Count > byRepo[j].Count
		}
		return byRepo[i].Name < byRepo[j].Name
	})

	byAuthor := make([]authorStats, 0, len(authorMap))
	for _, st := range authorMap {
		byAuthor = append(byAuthor, *st)
	}
	sort.Slice(byAuthor, func(i, j int) bool {
		if byAuthor[i].Count != byAuthor[j].Count {
			return byAuthor[i].Count > byAuthor[j].Count
		}
		return byAuthor[i].Name < byAuthor[j].Name
	})

	timeline := make([]monthStats, 0, len(monthCounts))
	for m, cnt := range monthCounts {
		timeline = append(timeline, monthStats{Month: m, Count: cnt})
	}
	sort.Slice(timeline, func(i, j int) bool { return timeline[i].Month < timeline[j].Month })

	res := analyticsResult{
		TotalMerged: len(changes),
		ByRepo:      byRepo,
		ByAuthor:    byAuthor,
		Timeline:    timeline,
	}
	res.DateRange.Start = startDate
	res.DateRange.End = endDate
	return res
}

func renderBar(count, maxCount int) string {
	const width = 30
	filled := 0
	if maxCount > 0 {
		filled = int(math.Round(float64(count) / float64(maxCount) * width))
	}
	filled = max(0, min(width, filled))
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

func renderAnalyticsTerminal(s output.Styler, res analyticsResult) string {
	var lines []string
	lines = append(lines,
		"",
		s.BoldCyan("  Contribution Analytics"),
		s.Dim(fmt.Sprintf("  %s  →  %s", res.DateRange.Start, res.DateRange.End)),
		"",
		s.Bold("  Total merged: "+s.Green(strconv.Itoa(res.TotalMerged))),
		"",
		s.BoldYellow("  ── Changes by Repository ──"),
		"",
	)
	maxRepo := 1
	if len(res.ByRepo) > 0 {
		maxRepo = res.ByRepo[0].Count
	}
	for i, r := range res.ByRepo {
		if i >= 15 {
			break
		}
		name := r.Name
		if runes := []rune(name); len(runes) > 35 {
			name = "..." + string(runes[len(runes)-32:])
		}
		lines = append(lines, fmt.Sprintf("  %s  %s  %s",
			s.Cyan(output.PadRight(name, 35)),
			s.Green(renderBar(r.Count, maxRepo)),
			s.Bold(strconv.Itoa(r.Count)),
		))
	}
	lines = append(lines, "", s.BoldYellow("  ── Changes by Author ──"), "")
	maxAuth := 1
	if len(res.ByAuthor) > 0 {
		maxAuth = res.ByAuthor[0].Count
	}
	for i, a := range res.ByAuthor {
		if i >= 10 {
			break
		}
		label := a.Name
		if runes := []rune(label); len(runes) > 25 {
			label = string(runes[:22]) + "..."
		}
		lines = append(lines, fmt.Sprintf("  %s  %s  %s",
			s.Magenta(output.PadRight(label, 25)),
			s.Green(renderBar(a.Count, maxAuth)),
			s.Bold(strconv.Itoa(a.Count)),
		))
	}
	lines = append(lines, "", s.BoldYellow("  ── Timeline ──"), "")
	maxMonth := 1
	for _, m := range res.Timeline {
		if m.Count > maxMonth {
			maxMonth = m.Count
		}
	}
	for _, m := range res.Timeline {
		lines = append(lines, fmt.Sprintf("  %s  %s  %s",
			s.Blue(m.Month),
			s.Green(renderBar(m.Count, maxMonth)),
			s.Bold(strconv.Itoa(m.Count)),
		))
	}
	lines = append(lines, "")
	return strings.Join(lines, "\n")
}

func renderAnalyticsMarkdown(res analyticsResult) string {
	var b strings.Builder
	b.WriteString("# Contribution Analytics\n\n")
	fmt.Fprintf(&b, "**Date range:** %s → %s\n", res.DateRange.Start, res.DateRange.End)
	fmt.Fprintf(&b, "**Total merged:** %d\n\n", res.TotalMerged)
	b.WriteString("## Changes by Repository\n\n| Repository | Count |\n|---|---|\n")
	for _, r := range res.ByRepo {
		fmt.Fprintf(&b, "| %s | %d |\n", r.Name, r.Count)
	}
	b.WriteString("\n## Changes by Author\n\n| Author | Email | Count |\n|---|---|---|\n")
	for _, a := range res.ByAuthor {
		fmt.Fprintf(&b, "| %s | %s | %d |\n", a.Name, a.Email, a.Count)
	}
	b.WriteString("\n## Timeline\n\n| Month | Count |\n|---|---|\n")
	for _, m := range res.Timeline {
		fmt.Fprintf(&b, "| %s | %d |\n", m.Month, m.Count)
	}
	return strings.TrimRight(b.String(), "\n")
}

func csvField(v string) string {
	return `"` + strings.ReplaceAll(v, `"`, `""`) + `"`
}

func renderAnalyticsCSV(res analyticsResult) string {
	lines := []string{"section,key,count"}
	for _, r := range res.ByRepo {
		lines = append(lines, fmt.Sprintf("repo,%s,%d", csvField(r.Name), r.Count))
	}
	for _, a := range res.ByAuthor {
		lines = append(lines, fmt.Sprintf("author,%s,%d", csvField(fmt.Sprintf("%s <%s>", a.Name, a.Email)), a.Count))
	}
	for _, m := range res.Timeline {
		lines = append(lines, fmt.Sprintf("timeline,%s,%d", csvField(m.Month), m.Count))
	}
	return strings.Join(lines, "\n")
}

func renderAnalyticsXML(res analyticsResult) string {
	var b strings.Builder
	b.WriteString(output.XMLHeader + "\n")
	b.WriteString("<analytics>\n")
	fmt.Fprintf(&b, "  <total_merged>%d</total_merged>\n", res.TotalMerged)
	fmt.Fprintf(&b, `  <date_range start="%s" end="%s"/>`+"\n", output.EscapeXML(res.DateRange.Start), output.EscapeXML(res.DateRange.End))
	b.WriteString("  <by_repo>\n")
	for _, r := range res.ByRepo {
		fmt.Fprintf(&b, `    <repo name="%s" count="%d"/>`+"\n", output.EscapeXML(r.Name), r.Count)
	}
	b.WriteString("  </by_repo>\n")
	b.WriteString("  <by_author>\n")
	for _, a := range res.ByAuthor {
		fmt.Fprintf(&b, `    <author name="%s" email="%s" count="%d"/>`+"\n", output.EscapeXML(a.Name), output.EscapeXML(a.Email), a.Count)
	}
	b.WriteString("  </by_author>\n")
	b.WriteString("  <timeline>\n")
	for _, m := range res.Timeline {
		fmt.Fprintf(&b, `    <month value="%s" count="%d"/>`+"\n", output.EscapeXML(m.Month), m.Count)
	}
	b.WriteString("  </timeline>\n")
	b.WriteString("</analytics>")
	return b.String()
}

var (
	updateReleaseURL = "https://api.github.com/repos/aaronshaf/ger/releases/latest"
	updateGoBinary   = "go"
)

func newUpdateCmd(env *Env) *cobra.Command {
	var skipPull bool
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Update ger to the latest version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s := env.outStyle()
			if !skipPull {
				env.println(s.Dim("Checking for updates..."))
				client := &http.Client{Timeout: 15 * time.Second}
				req, err := http.NewRequestWithContext(cmd.Context(), http.MethodGet, updateReleaseURL, nil)
				if err != nil {
					return apperr.Wrap(apperr.KindNetwork, err, "Failed to check latest version: %v", err)
				}
				req.Header.Set("User-Agent", "ger/"+env.Version)
				resp, err := client.Do(req)
				if err != nil {
					return apperr.Wrap(apperr.KindNetwork, err, "Failed to check latest version: %v", err)
				}
				defer func() { _ = resp.Body.Close() }()
				if resp.StatusCode == http.StatusOK {
					var rel struct {
						TagName string `json:"tag_name"`
					}
					if err := json.NewDecoder(resp.Body).Decode(&rel); err == nil && rel.TagName != "" {
						env.printf("  Current: %s\n", s.Cyan(env.Version))
						env.printf("  Latest:  %s\n", s.Cyan(rel.TagName))
						if strings.TrimPrefix(env.Version, "v") == strings.TrimPrefix(rel.TagName, "v") {
							env.println(s.Green(fmt.Sprintf("✓ Already up to date (%s)", env.Version)))
							return nil
						}
						env.println("")
					}
				}
			}

			env.println(s.Dim("Installing github.com/aaronshaf/ger/cmd/ger@latest..."))
			installCmd := exec.CommandContext(cmd.Context(), updateGoBinary, "install", "github.com/aaronshaf/ger/cmd/ger@latest")
			installCmd.Stdout = env.Stdout
			installCmd.Stderr = env.Stderr
			if err := installCmd.Run(); err != nil {
				return apperr.Wrap(apperr.KindInternal, err, "Install failed: %v", err)
			}
			env.println("\n" + s.Green("✓ ger updated successfully"))
			return nil
		},
	}
	cmd.Flags().BoolVar(&skipPull, "skip-pull", false, "Skip version check and install directly")
	setXMLTag(cmd, "update_result")
	return cmd
}
