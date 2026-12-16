package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/aaronshaf/ger/internal/apperr"
	"github.com/aaronshaf/ger/internal/config"
	"github.com/aaronshaf/ger/internal/gerrit"
	"github.com/aaronshaf/ger/internal/output"
)

var (
	buildStartedRe  = regexp.MustCompile(`(?i)Build\s+Started`)
	verifiedPlusRe  = regexp.MustCompile(`Verified\s*\+\s*1`)
	verifiedMinusRe = regexp.MustCompile(`Verified\s*-\s*1`)
	urlExtractRe    = regexp.MustCompile(`https?://[^\s<>"{}|\\^` + "`" + `\[\]]+`)
)

// ParseBuildStatus determines build state from change messages.
func ParseBuildStatus(messages []gerrit.MessageInfo) string {
	if len(messages) == 0 {
		return "pending"
	}
	lastBuildDate := ""
	lastBuildRev := 0
	for _, m := range messages {
		if buildStartedRe.MatchString(m.Message) {
			lastBuildDate = m.Date
			lastBuildRev = m.RevisionNumber
		}
	}
	if lastBuildDate == "" {
		return "pending"
	}
	for _, m := range messages {
		if m.Date <= lastBuildDate {
			continue
		}
		if lastBuildRev > 0 && m.RevisionNumber > 0 && m.RevisionNumber != lastBuildRev {
			continue
		}
		if verifiedPlusRe.MatchString(m.Message) {
			return "success"
		}
		if verifiedMinusRe.MatchString(m.Message) {
			return "failure"
		}
	}
	return "running"
}

func newBuildStatusCmd(env *Env) *cobra.Command {
	var (
		watch      bool
		interval   int
		timeout    int
		exitStatus bool
	)
	cmd := &cobra.Command{
		Use:   "build-status [change-id]",
		Short: "Check build status from Gerrit messages (auto-detects from HEAD if omitted)",
		Long: `Check CI build status by parsing Gerrit change messages.

Outputs JSON: {"state":"pending|running|success|failure|not_found"}

Exit codes:
  0  Default for all states
  1  Only when --exit-status is set AND build fails
  2  Timeout reached in watch mode
  3  API/network/other errors`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			arg := ""
			if len(args) > 0 {
				arg = args[0]
			}
			changeID, err := env.resolveChangeID(cmd.Context(), arg)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return err
				}
				env.warnf("Error: %s\n", err.Error())
				return apperr.ExitWith(3, err.Error(), true)
			}
			client, _, err := env.client()
			if err != nil {
				env.warnf("Error: %s\n", err.Error())
				return apperr.ExitWith(3, err.Error(), true)
			}

			if interval < 1 {
				interval = 1
			}
			if timeout < 1 {
				timeout = 1
			}

			writeState := func(state string) {
				b, _ := json.Marshal(struct {
					State string `json:"state"`
				}{State: state})
				env.println(string(b))
			}

			fetchState := func() (string, error) {
				msgs, err := client.GetMessages(cmd.Context(), changeID)
				if err != nil {
					if ae, ok := apperr.As(err); ok && ae.StatusCode == http.StatusNotFound {
						return "not_found", nil
					}
					return "", err
				}
				return ParseBuildStatus(msgs), nil
			}

			var finalState string
			if !watch {
				state, err := fetchState()
				if err != nil {
					if errors.Is(err, context.Canceled) {
						return err
					}
					env.warnf("Error: %s\n", err.Error())
					return apperr.ExitWith(3, err.Error(), true)
				}
				writeState(state)
				finalState = state
			} else {
				start := env.now()
				timeoutDur := time.Duration(timeout) * time.Second
				intervalDur := time.Duration(interval) * time.Second
				for {
					if env.now().Sub(start) > timeoutDur {
						msg := fmt.Sprintf("Build status check timed out after %ds", timeout)
						env.warnf("Error: %s\n", msg)
						return apperr.ExitWith(2, msg, true)
					}
					state, err := fetchState()
					if err != nil {
						if errors.Is(err, context.Canceled) {
							return err
						}
						env.warnf("Error: %s\n", err.Error())
						return apperr.ExitWith(3, err.Error(), true)
					}
					if env.now().Sub(start) > timeoutDur {
						msg := fmt.Sprintf("Build status check timed out after %ds", timeout)
						env.warnf("Error: %s\n", msg)
						return apperr.ExitWith(2, msg, true)
					}
					writeState(state)
					finalState = state
					if state == "success" || state == "not_found" {
						break
					}
					if state == "failure" {
						if err := env.sleep(cmd.Context(), intervalDur); err != nil {
							return err
						}
						break
					}
					if err := env.sleep(cmd.Context(), intervalDur); err != nil {
						return err
					}
				}
			}

			if exitStatus && finalState == "failure" {
				return apperr.ExitWith(1, "Build failed", true)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&watch, "watch", false, "Watch build status until completion")
	cmd.Flags().IntVarP(&interval, "interval", "i", 10, "Refresh interval in seconds")
	cmd.Flags().IntVar(&timeout, "timeout", 1800, "Maximum wait time in seconds")
	cmd.Flags().BoolVar(&exitStatus, "exit-status", false, "Exit with non-zero status if build fails")
	return cmd
}

func newRetriggerCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	cmd := &cobra.Command{
		Use:   "retrigger [change-id]",
		Short: "Post the CI retrigger comment on a change (auto-detects from HEAD if omitted)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			arg := ""
			if len(args) > 0 {
				arg = args[0]
			}
			changeID, err := env.resolveChangeID(cmd.Context(), arg)
			if err != nil {
				return err
			}
			client, cfg, err := env.client()
			if err != nil {
				return err
			}

			comment := strings.TrimSpace(cfg.RetriggerComment)
			if comment == "" {
				s := env.outStyle()
				if !jsonOut && !xmlOut {
					env.println(s.Yellow("No retrigger comment configured."))
					env.println(s.Dim("This comment will be posted to trigger CI. It will be saved to config."))
					env.printf("CI retrigger comment: ")
				}
				reader := bufio.NewReader(env.Stdin)
				line, _ := reader.ReadString('\n')
				comment = strings.TrimSpace(line)
				if comment == "" {
					return apperr.New(apperr.KindValidation, "Retrigger comment cannot be empty")
				}
				cfg.RetriggerComment = comment
				if err := config.Write(cfg); err != nil {
					return err
				}
				if !jsonOut && !xmlOut {
					env.println(s.Dim("  Retrigger comment saved to config"))
				}
			}

			s := env.outStyle()
			if !jsonOut && !xmlOut {
				env.println(s.Bold("Retriggering CI for change " + s.Cyan(changeID) + "..."))
			}
			if err := client.PostReview(cmd.Context(), changeID, gerrit.ReviewInput{Message: comment}); err != nil {
				return err
			}

			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{"status": "success", "change_id": changeID}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<retrigger>")
				env.println("  <status>success</status>")
				env.printf("  <change_id>%s</change_id>\n", output.CDATA(changeID))
				env.println("</retrigger>")
			default:
				env.println(s.Green("  ✓ CI retrigger comment posted"))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "retrigger_result")
	return cmd
}

func newExtractURLCmd(env *Env) *cobra.Command {
	var (
		includeComments bool
		useRegex        bool
		jsonOut         bool
		xmlOut          bool
	)
	cmd := &cobra.Command{
		Use:   "extract-url <pattern> [change-id]",
		Short: "Extract URLs from change messages and comments (auto-detects from HEAD if omitted)",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
			}
			pattern := args[0]
			if pattern == "" {
				return apperr.New(apperr.KindValidation, "Pattern cannot be empty")
			}
			if len(pattern) > 500 {
				return apperr.New(apperr.KindValidation, "Pattern is too long (max 500 characters)")
			}

			var re *regexp.Regexp
			if useRegex {
				var err error
				re, err = regexp.Compile(pattern)
				if err != nil {
					return apperr.New(apperr.KindValidation, "Invalid regular expression: %v", err)
				}
			}

			changeArg := ""
			if len(args) > 1 {
				changeArg = args[1]
			}
			changeID, err := env.resolveChangeID(cmd.Context(), changeArg)
			if err != nil {
				return err
			}
			client, _, err := env.client()
			if err != nil {
				return err
			}

			messages, err := client.GetMessages(cmd.Context(), changeID)
			if err != nil {
				return err
			}
			sort.SliceStable(messages, func(i, j int) bool {
				return messages[i].Date < messages[j].Date
			})

			lowerPattern := strings.ToLower(pattern)
			matchURLs := func(text string) []string {
				found := urlExtractRe.FindAllString(text, -1)
				var matched []string
				for _, u := range found {
					if useRegex {
						if re.MatchString(u) {
							matched = append(matched, u)
						}
					} else if strings.Contains(strings.ToLower(u), lowerPattern) {
						matched = append(matched, u)
					}
				}
				return matched
			}

			urls := make([]string, 0)
			for _, m := range messages {
				urls = append(urls, matchURLs(m.Message)...)
			}
			if includeComments {
				byPath, err := client.GetAllComments(cmd.Context(), changeID)
				if err != nil {
					return err
				}
				comments := gerrit.FlattenComments(byPath)
				sort.SliceStable(comments, func(i, j int) bool {
					return comments[i].Updated < comments[j].Updated
				})
				for _, c := range comments {
					urls = append(urls, matchURLs(c.Message)...)
				}
			}

			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{
					"status": "success",
					"urls":   urls,
				}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<extract_url_result>")
				env.println("  <status>success</status>")
				env.println("  <urls>")
				env.printf("    <count>%d</count>\n", len(urls))
				for _, u := range urls {
					env.printf("    <url>%s</url>\n", output.EscapeXML(u))
				}
				env.println("  </urls>")
				env.println("</extract_url_result>")
			default:
				for _, u := range urls {
					env.println(u)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&includeComments, "include-comments", false, "Also search inline comments (default: messages only)")
	cmd.Flags().BoolVar(&useRegex, "regex", false, "Treat pattern as regular expression instead of substring match")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "extract_url_result")
	return cmd
}

func newFailuresCmd(env *Env) *cobra.Command {
	var jsonOut, xmlOut bool
	var authorFilter string
	cmd := &cobra.Command{
		Use:   "failures [change-id]",
		Short: "Get the most recent CI build failure link from change messages",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFormatFlags(jsonOut, xmlOut); err != nil {
				return err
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
			messages, err := client.GetMessages(cmd.Context(), changeID)
			if err != nil {
				return err
			}

			filter := strings.ToLower(strings.TrimSpace(authorFilter))
			link := ""
			for i := len(messages) - 1; i >= 0; i-- {
				m := messages[i]
				if filter != "" {
					if m.Author == nil {
						continue
					}
					who := strings.ToLower(m.Author.Name)
					if who == "" {
						who = strings.ToLower(m.Author.Username)
					}
					if who == "" {
						who = strings.ToLower(m.Author.Email)
					}
					if !strings.Contains(who, filter) {
						continue
					}
				}
				if !verifiedMinusRe.MatchString(m.Message) {
					continue
				}
				if match := urlExtractRe.FindString(m.Message); match != "" {
					link = match
					break
				}
			}

			if link == "" {
				switch {
				case jsonOut:
					env.println(output.JSON(map[string]any{"status": "not_found", "change_id": changeID}))
				case xmlOut:
					env.println(output.XMLHeader)
					env.println("<failures>")
					env.println("  <status>not_found</status>")
					env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
					env.println("</failures>")
				default:
					env.println("No build failure links found")
				}
				return nil
			}

			switch {
			case jsonOut:
				env.println(output.JSON(map[string]any{"status": "found", "change_id": changeID, "url": link}))
			case xmlOut:
				env.println(output.XMLHeader)
				env.println("<failures>")
				env.println("  <status>found</status>")
				env.printf("  <change_id>%s</change_id>\n", output.EscapeXML(changeID))
				env.printf("  <url>%s</url>\n", output.EscapeXML(link))
				env.println("</failures>")
			default:
				env.println(link)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&authorFilter, "author", "", "Filter messages by CI bot author substring (case-insensitive)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "JSON output for programmatic consumption")
	cmd.Flags().BoolVar(&xmlOut, "xml", false, "XML output for LLM consumption")
	setXMLTag(cmd, "failures_result")
	return cmd
}
