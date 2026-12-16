package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultEventPollInterval = 30 * time.Second
	maxSeenCommentIDs        = 500
	cursorVersion            = 1
	codeEventResourceError   = -32002

	eventChangeUpdated   = "gerrit.change.updated"
	eventCommentCreated  = "gerrit.comment.created"
	eventIncomingUpdated = "gerrit.incoming.updated"
)

type eventTypeSpec struct {
	Name          string     `json:"name"`
	Title         string     `json:"title,omitempty"`
	Description   string     `json:"description"`
	Delivery      []string   `json:"delivery"`
	InputSchema   jsonSchema `json:"inputSchema"`
	PayloadSchema jsonSchema `json:"payloadSchema"`
}

type eventsListResult struct {
	ResultType string          `json:"resultType"`
	EventTypes []eventTypeSpec `json:"eventTypes"`
}

type eventOccurrence struct {
	EventID   string         `json:"eventId"`
	Name      string         `json:"name"`
	Timestamp string         `json:"timestamp"`
	Cursor    string         `json:"cursor"`
	Data      map[string]any `json:"data"`
}

type eventsPollResult struct {
	Events    []eventOccurrence `json:"events"`
	Cursor    string            `json:"cursor"`
	Truncated bool              `json:"truncated"`
}

type eventsStreamResult struct {
	Cursor     string `json:"cursor"`
	EventCount int    `json:"eventCount"`
	Truncated  bool   `json:"truncated"`
}

type eventEngine struct {
	run          Runner
	pollInterval time.Duration
	now          func() time.Time
	specs        []eventTypeSpec
}

func newEventEngine(run Runner, pollInterval time.Duration, now func() time.Time) *eventEngine {
	if run == nil {
		run = func(context.Context, []string, string, string, string) (string, string, int) {
			return "", "runner not configured", 70
		}
	}
	if pollInterval <= 0 {
		pollInterval = defaultEventPollInterval
	}
	if now == nil {
		now = time.Now
	}
	return &eventEngine{
		run:          run,
		pollInterval: pollInterval,
		now:          now,
		specs:        registeredEventTypes(),
	}
}

func registeredEventTypes() []eventTypeSpec {
	return []eventTypeSpec{
		{
			Name:        eventChangeUpdated,
			Title:       "Gerrit Change Updated",
			Description: "Emitted when a Gerrit change snapshot updates (status, patchset, labels, subject, submittable, or unresolved comments)",
			Delivery:    []string{"poll", "push"},
			InputSchema: jsonSchema{
				Type: "object",
				Properties: withCommonProps(map[string]schemaProp{
					"change_id": {Type: "string", Description: "Change number, Change-Id, or URL (auto-detects from HEAD if omitted)"},
				}),
			},
			PayloadSchema: jsonSchema{
				Type: "object",
				Properties: map[string]schemaProp{
					"change_number":            {Type: "integer", Description: "Numeric Gerrit change number"},
					"change_id":                {Type: "string", Description: "Gerrit Change-Id"},
					"subject":                  {Type: "string", Description: "Change subject"},
					"status":                   {Type: "string", Description: "Change status (NEW, MERGED, ABANDONED)"},
					"updated":                  {Type: "string", Description: "Last updated timestamp"},
					"current_patchset":         {Type: "integer", Description: "Current patchset number"},
					"unresolved_comment_count": {Type: "integer", Description: "Count of unresolved comments"},
					"submittable":              {Type: "boolean", Description: "Whether the change is submittable"},
					"previous_updated":         {Type: "string", Description: "Previous updated timestamp from prior cursor"},
				},
			},
		},
		{
			Name:        eventCommentCreated,
			Title:       "Gerrit Comment Created",
			Description: "Emitted when a new inline or robot comment appears on a Gerrit change",
			Delivery:    []string{"poll", "push"},
			InputSchema: jsonSchema{
				Type: "object",
				Properties: withCommonProps(map[string]schemaProp{
					"change_id":  {Type: "string", Description: "Change number, Change-Id, or URL (auto-detects from HEAD if omitted)"},
					"unresolved": {Type: "boolean", Description: "Only track unresolved comment threads"},
					"robot":      {Type: "boolean", Description: "Include robot/CI comments"},
				}),
			},
			PayloadSchema: jsonSchema{
				Type: "object",
				Properties: map[string]schemaProp{
					"change_id":   {Type: "string", Description: "Target change identifier"},
					"comment_id":  {Type: "string", Description: "Unique Gerrit comment ID"},
					"path":        {Type: "string", Description: "File path of the comment"},
					"line":        {Type: "integer", Description: "Line number of the comment"},
					"patch_set":   {Type: "integer", Description: "Patchset number of the comment"},
					"author":      {Type: "string", Description: "Comment author name"},
					"message":     {Type: "string", Description: "Comment body text"},
					"updated":     {Type: "string", Description: "Comment timestamp"},
					"unresolved":  {Type: "boolean", Description: "Whether the comment is unresolved"},
					"in_reply_to": {Type: "string", Description: "Parent comment ID if a reply"},
				},
			},
		},
		{
			Name:        eventIncomingUpdated,
			Title:       "Gerrit Incoming Queue Updated",
			Description: "Emitted when a change in the incoming review queue or search query is added or updated",
			Delivery:    []string{"poll", "push"},
			InputSchema: jsonSchema{
				Type: "object",
				Properties: withCommonProps(map[string]schemaProp{
					"query": {Type: "string", Description: "Optional Gerrit search query (runs incoming queue if omitted)"},
					"limit": {Type: "integer", Description: "Maximum number of changes to fetch when query is provided", Default: 25},
				}),
			},
			PayloadSchema: jsonSchema{
				Type: "object",
				Properties: map[string]schemaProp{
					"number":    {Type: "integer", Description: "Numeric Gerrit change number"},
					"change_id": {Type: "string", Description: "Gerrit Change-Id"},
					"project":   {Type: "string", Description: "Gerrit project name"},
					"branch":    {Type: "string", Description: "Target branch"},
					"subject":   {Type: "string", Description: "Change subject"},
					"status":    {Type: "string", Description: "Change status"},
					"owner":     {Type: "string", Description: "Change owner name"},
					"updated":   {Type: "string", Description: "Last updated timestamp"},
				},
			},
		},
	}
}

func (e *eventEngine) List() eventsListResult {
	out := make([]eventTypeSpec, len(e.specs))
	copy(out, e.specs)
	return eventsListResult{
		ResultType: "complete",
		EventTypes: out,
	}
}

type eventsPollParams struct {
	Name           string          `json:"name"`
	Arguments      json.RawMessage `json:"arguments"`
	Cursor         string          `json:"cursor"`
	Limit          int             `json:"limit"`
	IncludeInitial bool            `json:"include_initial"`
}

type eventsStreamParams struct {
	Name           string          `json:"name"`
	Arguments      json.RawMessage `json:"arguments"`
	Cursor         string          `json:"cursor"`
	IncludeInitial bool            `json:"include_initial"`
	MaxEvents      int             `json:"max_events"`
	MaxPolls       int             `json:"max_polls"`
}

type eventCursor struct {
	Version     int               `json:"v"`
	Event       string            `json:"event"`
	Updated     string            `json:"updated,omitempty"`
	Fingerprint string            `json:"fp,omitempty"`
	SeenIDs     []string          `json:"seen_ids,omitempty"`
	Watermarks  map[string]string `json:"watermarks,omitempty"`
}

func encodeCursor(c eventCursor) string {
	c.Version = cursorVersion
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

const (
	maxCursorBytes = 64 * 1024
)

func decodeCursor(raw, expectedEvent string) (eventCursor, bool, *rpcError) {
	if raw == "" {
		return eventCursor{Version: cursorVersion, Event: expectedEvent}, false, nil
	}
	if len(raw) > maxCursorBytes {
		return eventCursor{}, false, &rpcError{Code: codeInvalidParams, Message: "Invalid cursor: exceeds maximum length"}
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return eventCursor{}, false, &rpcError{Code: codeInvalidParams, Message: "Invalid cursor: " + err.Error()}
	}
	var c eventCursor
	if err := json.Unmarshal(decoded, &c); err != nil {
		return eventCursor{}, false, &rpcError{Code: codeInvalidParams, Message: "Invalid cursor: " + err.Error()}
	}
	if c.Version != cursorVersion || c.Event != expectedEvent {
		return eventCursor{}, false, &rpcError{Code: codeInvalidParams, Message: "Invalid cursor: mismatched event type or version"}
	}
	return c, true, nil
}

func normalizeRawArgs(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return json.RawMessage("{}")
	}
	return raw
}

func (e *eventEngine) Poll(ctx context.Context, rawParams json.RawMessage) (eventsPollResult, *rpcError) {
	var params eventsPollParams
	if err := json.Unmarshal(normalizeRawArgs(rawParams), &params); err != nil {
		return eventsPollResult{}, &rpcError{Code: codeInvalidParams, Message: "Invalid params: " + err.Error()}
	}
	name := strings.TrimSpace(params.Name)
	if name == "" {
		return eventsPollResult{}, &rpcError{Code: codeInvalidParams, Message: "Invalid params: name is required"}
	}
	if params.Limit < 0 {
		return eventsPollResult{}, &rpcError{Code: codeInvalidParams, Message: "Invalid params: limit must be non-negative"}
	}

	switch name {
	case eventChangeUpdated:
		return e.pollChangeUpdated(ctx, params)
	case eventCommentCreated:
		return e.pollCommentCreated(ctx, params)
	case eventIncomingUpdated:
		return e.pollIncomingUpdated(ctx, params)
	default:
		return eventsPollResult{}, &rpcError{Code: codeInvalidParams, Message: "Unknown event type: " + name}
	}
}

func (e *eventEngine) Stream(
	ctx context.Context,
	rawParams json.RawMessage,
	emit func(ev eventOccurrence) error,
	progress func(count int, msg string),
) (eventsStreamResult, *rpcError) {
	var params eventsStreamParams
	if err := json.Unmarshal(normalizeRawArgs(rawParams), &params); err != nil {
		return eventsStreamResult{}, &rpcError{Code: codeInvalidParams, Message: "Invalid params: " + err.Error()}
	}
	if params.MaxEvents < 0 || params.MaxPolls < 0 {
		return eventsStreamResult{}, &rpcError{Code: codeInvalidParams, Message: "Invalid params: max_events and max_polls must be non-negative"}
	}

	cursor := params.Cursor
	includeInitial := params.IncludeInitial
	totalEmitted := 0
	polls := 0
	failures := 0
	truncated := false

	for {
		pollReq := eventsPollParams{
			Name:           params.Name,
			Arguments:      params.Arguments,
			Cursor:         cursor,
			IncludeInitial: includeInitial,
		}
		if params.MaxEvents > 0 {
			pollReq.Limit = params.MaxEvents - totalEmitted
		}
		rawPoll, _ := json.Marshal(pollReq)
		res, rpcErr := e.Poll(ctx, rawPoll)
		if rpcErr != nil {
			if polls == 0 || rpcErr.Code != codeEventResourceError {
				return eventsStreamResult{}, rpcErr
			}
			failures++
			polls++
			if params.MaxPolls > 0 && polls >= params.MaxPolls {
				return eventsStreamResult{
					Cursor:     cursor,
					EventCount: totalEmitted,
					Truncated:  truncated,
				}, nil
			}
		} else {
			failures = 0
			for _, ev := range res.Events {
				if emit != nil {
					if err := emit(ev); err != nil {
						return eventsStreamResult{}, &rpcError{Code: codeEventResourceError, Message: err.Error()}
					}
				}
				totalEmitted++
				if progress != nil {
					progress(totalEmitted, fmt.Sprintf("emitted %s (%s)", ev.Name, ev.EventID))
				}
			}

			polls++
			cursor = res.Cursor
			truncated = res.Truncated
			includeInitial = false

			if (params.MaxEvents > 0 && totalEmitted >= params.MaxEvents) || (params.MaxPolls > 0 && polls >= params.MaxPolls) {
				return eventsStreamResult{
					Cursor:     cursor,
					EventCount: totalEmitted,
					Truncated:  truncated,
				}, nil
			}
		}

		timer := time.NewTimer(backoffInterval(e.pollInterval, failures))
		select {
		case <-ctx.Done():
			timer.Stop()
			return eventsStreamResult{
				Cursor:     cursor,
				EventCount: totalEmitted,
				Truncated:  truncated,
			}, nil
		case <-timer.C:
		}
	}
}

type changeEventArgs struct {
	ChangeID string `json:"change_id"`
	Profile  string `json:"profile"`
	WorkDir  string `json:"work_dir"`
}

type changeSnapshot struct {
	Number                 int    `json:"number"`
	ChangeID               string `json:"change_id"`
	Subject                string `json:"subject"`
	Status                 string `json:"status"`
	Updated                string `json:"updated"`
	CurrentPatchset        int    `json:"current_patchset"`
	UnresolvedCommentCount int    `json:"unresolved_comment_count"`
	Submittable            bool   `json:"submittable"`
	LabelsDigest           string `json:"labels_digest,omitempty"`
}

func (e *eventEngine) pollChangeUpdated(ctx context.Context, params eventsPollParams) (eventsPollResult, *rpcError) {
	cur, hasCursor, rpcErr := decodeCursor(params.Cursor, eventChangeUpdated)
	if rpcErr != nil {
		return eventsPollResult{}, rpcErr
	}
	var args changeEventArgs
	if err := json.Unmarshal(normalizeRawArgs(params.Arguments), &args); err != nil {
		return eventsPollResult{}, &rpcError{Code: codeInvalidParams, Message: "Invalid arguments: " + err.Error()}
	}

	cliArgs := appendOptionalChangeID([]string{"show", "--meta-only", "--json"}, args.ChangeID)
	stdout, stderr, exitCode := e.run(ctx, cliArgs, "", args.WorkDir, args.Profile)
	if exitCode != 0 {
		return eventsPollResult{}, &rpcError{Code: codeEventResourceError, Message: bestErrorText(stdout, stderr, exitCode)}
	}

	var payload struct {
		Change *struct {
			Number                 int             `json:"number"`
			ChangeID               string          `json:"change_id"`
			ID                     string          `json:"id"`
			Subject                string          `json:"subject"`
			Status                 string          `json:"status"`
			Updated                string          `json:"updated"`
			CurrentPatchset        int             `json:"current_patchset"`
			Patchset               int             `json:"patchset"`
			UnresolvedCommentCount int             `json:"unresolved_comment_count"`
			Submittable            bool            `json:"submittable"`
			Labels                 json.RawMessage `json:"labels"`
		} `json:"change"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		return eventsPollResult{}, &rpcError{Code: codeEventResourceError, Message: "invalid show JSON: " + err.Error()}
	}
	if payload.Change == nil {
		return eventsPollResult{}, &rpcError{Code: codeEventResourceError, Message: "invalid show JSON: missing change object"}
	}

	ch := payload.Change
	cid := firstNonEmpty(ch.ChangeID, ch.ID)
	ps := firstNonZero(ch.CurrentPatchset, ch.Patchset)
	snap := changeSnapshot{
		Number:                 ch.Number,
		ChangeID:               cid,
		Subject:                ch.Subject,
		Status:                 ch.Status,
		Updated:                ch.Updated,
		CurrentPatchset:        ps,
		UnresolvedCommentCount: ch.UnresolvedCommentCount,
		Submittable:            ch.Submittable,
		LabelsDigest:           canonicalJSONDigest(ch.Labels),
	}
	snapBytes, _ := json.Marshal(snap)
	fp := sha256Hex(string(snapBytes))
	nextCursor := encodeCursor(eventCursor{
		Event:       eventChangeUpdated,
		Updated:     ch.Updated,
		Fingerprint: fp,
	})

	shouldEmit := (!hasCursor && params.IncludeInitial) || (hasCursor && fp != cur.Fingerprint)
	if !shouldEmit {
		outCursor := params.Cursor
		if !hasCursor {
			outCursor = nextCursor
		}
		return eventsPollResult{
			Events: []eventOccurrence{},
			Cursor: outCursor,
		}, nil
	}

	previousUpdated := ""
	if hasCursor {
		previousUpdated = cur.Updated
	}
	ev := eventOccurrence{
		EventID:   eventID(eventChangeUpdated, strconv.Itoa(snap.Number), snap.ChangeID, fp),
		Name:      eventChangeUpdated,
		Timestamp: e.now().UTC().Format(time.RFC3339),
		Cursor:    nextCursor,
		Data: map[string]any{
			"change_number":            snap.Number,
			"change_id":                snap.ChangeID,
			"subject":                  snap.Subject,
			"status":                   snap.Status,
			"updated":                  snap.Updated,
			"current_patchset":         snap.CurrentPatchset,
			"unresolved_comment_count": snap.UnresolvedCommentCount,
			"submittable":              snap.Submittable,
			"previous_updated":         previousUpdated,
		},
	}
	return eventsPollResult{
		Events: []eventOccurrence{ev},
		Cursor: nextCursor,
	}, nil
}

type commentEventArgs struct {
	ChangeID   string `json:"change_id"`
	Unresolved bool   `json:"unresolved"`
	Robot      bool   `json:"robot"`
	Profile    string `json:"profile"`
	WorkDir    string `json:"work_dir"`
}

func (e *eventEngine) pollCommentCreated(ctx context.Context, params eventsPollParams) (eventsPollResult, *rpcError) {
	cur, hasCursor, rpcErr := decodeCursor(params.Cursor, eventCommentCreated)
	if rpcErr != nil {
		return eventsPollResult{}, rpcErr
	}
	var args commentEventArgs
	if err := json.Unmarshal(normalizeRawArgs(params.Arguments), &args); err != nil {
		return eventsPollResult{}, &rpcError{Code: codeInvalidParams, Message: "Invalid arguments: " + err.Error()}
	}

	cliArgs := []string{"comments"}
	if args.Unresolved {
		cliArgs = append(cliArgs, "--unresolved")
	}
	if args.Robot {
		cliArgs = append(cliArgs, "--robot")
	}
	cliArgs = append(cliArgs, "--no-context", "--json")
	cliArgs = appendOptionalChangeID(cliArgs, args.ChangeID)

	stdout, stderr, exitCode := e.run(ctx, cliArgs, "", args.WorkDir, args.Profile)
	if exitCode != 0 {
		return eventsPollResult{}, &rpcError{Code: codeEventResourceError, Message: bestErrorText(stdout, stderr, exitCode)}
	}

	type rawComment struct {
		ID         string          `json:"id"`
		Path       string          `json:"path"`
		Line       int             `json:"line"`
		PatchSet   int             `json:"patch_set"`
		Author     json.RawMessage `json:"author"`
		Message    string          `json:"message"`
		Updated    string          `json:"updated"`
		Unresolved bool            `json:"unresolved"`
		InReplyTo  string          `json:"in_reply_to"`
	}
	var payload struct {
		ChangeID string       `json:"change_id"`
		Comments []rawComment `json:"comments"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		return eventsPollResult{}, &rpcError{Code: codeEventResourceError, Message: "invalid comments JSON: " + err.Error()}
	}

	changeID := firstNonEmpty(payload.ChangeID, strings.TrimSpace(args.ChangeID))
	sort.SliceStable(payload.Comments, func(i, j int) bool {
		return payload.Comments[i].Updated < payload.Comments[j].Updated
	})

	seen := append([]string(nil), cur.SeenIDs...)
	seenSet := make(map[string]struct{}, len(seen))
	for _, id := range seen {
		seenSet[id] = struct{}{}
	}
	watermark := cur.Updated

	commentID := func(c rawComment) string {
		if c.ID != "" {
			return c.ID
		}
		return eventID("comment", changeID, c.Path, strconv.Itoa(c.Line), strconv.Itoa(c.PatchSet), c.Updated, c.Message)
	}

	if !hasCursor && !params.IncludeInitial {
		for _, c := range payload.Comments {
			cid := commentID(c)
			if _, ok := seenSet[cid]; !ok {
				seenSet[cid] = struct{}{}
				seen = append(seen, cid)
			}
			if c.Updated > watermark {
				watermark = c.Updated
			}
		}
		return eventsPollResult{
			Events: []eventOccurrence{},
			Cursor: encodeCursor(eventCursor{
				Event:   eventCommentCreated,
				Updated: watermark,
				SeenIDs: capSeenIDs(seen),
			}),
		}, nil
	}

	type unseenEntry struct {
		id string
		c  rawComment
	}
	var unseen []unseenEntry
	for _, c := range payload.Comments {
		cid := commentID(c)
		if _, ok := seenSet[cid]; ok {
			continue
		}
		if hasCursor && cur.Updated != "" && c.Updated != "" && c.Updated < cur.Updated {
			continue
		}
		unseen = append(unseen, unseenEntry{id: cid, c: c})
	}

	truncated := false
	if params.Limit > 0 && len(unseen) > params.Limit {
		truncated = true
		unseen = unseen[:params.Limit]
	}

	events := make([]eventOccurrence, 0, len(unseen))
	ts := e.now().UTC().Format(time.RFC3339)
	for _, item := range unseen {
		seenSet[item.id] = struct{}{}
		seen = append(seen, item.id)
		if item.c.Updated > watermark {
			watermark = item.c.Updated
		}
		evCursor := encodeCursor(eventCursor{
			Event:   eventCommentCreated,
			Updated: watermark,
			SeenIDs: capSeenIDs(seen),
		})
		events = append(events, eventOccurrence{
			EventID:   eventID(eventCommentCreated, changeID, item.id, item.c.Updated),
			Name:      eventCommentCreated,
			Timestamp: ts,
			Cursor:    evCursor,
			Data: map[string]any{
				"change_id":   changeID,
				"comment_id":  item.id,
				"path":        item.c.Path,
				"line":        item.c.Line,
				"patch_set":   item.c.PatchSet,
				"author":      extractPersonName(item.c.Author),
				"message":     item.c.Message,
				"updated":     item.c.Updated,
				"unresolved":  item.c.Unresolved,
				"in_reply_to": item.c.InReplyTo,
			},
		})
	}

	if len(events) == 0 {
		outCursor := params.Cursor
		if !hasCursor {
			outCursor = encodeCursor(eventCursor{
				Event:   eventCommentCreated,
				SeenIDs: capSeenIDs(seen),
			})
		}
		return eventsPollResult{
			Events: events,
			Cursor: outCursor,
		}, nil
	}

	return eventsPollResult{
		Events:    events,
		Cursor:    events[len(events)-1].Cursor,
		Truncated: truncated,
	}, nil
}

type incomingEventArgs struct {
	Query   string `json:"query"`
	Limit   int    `json:"limit"`
	Profile string `json:"profile"`
	WorkDir string `json:"work_dir"`
}

func (e *eventEngine) pollIncomingUpdated(ctx context.Context, params eventsPollParams) (eventsPollResult, *rpcError) {
	cur, hasCursor, rpcErr := decodeCursor(params.Cursor, eventIncomingUpdated)
	if rpcErr != nil {
		return eventsPollResult{}, rpcErr
	}
	var args incomingEventArgs
	if err := json.Unmarshal(normalizeRawArgs(params.Arguments), &args); err != nil {
		return eventsPollResult{}, &rpcError{Code: codeInvalidParams, Message: "Invalid arguments: " + err.Error()}
	}
	if args.Limit < 0 {
		return eventsPollResult{}, &rpcError{Code: codeInvalidParams, Message: "Invalid arguments: limit must be non-negative"}
	}

	var cliArgs []string
	if q := strings.TrimSpace(args.Query); q != "" {
		cliArgs = []string{"search"}
		if args.Limit > 0 {
			cliArgs = append(cliArgs, "--limit", strconv.Itoa(args.Limit))
		}
		cliArgs = appendPositional(append(cliArgs, "--json"), q)
	} else {
		cliArgs = []string{"incoming", "--json"}
	}

	stdout, stderr, exitCode := e.run(ctx, cliArgs, "", args.WorkDir, args.Profile)
	if exitCode != 0 {
		return eventsPollResult{}, &rpcError{Code: codeEventResourceError, Message: bestErrorText(stdout, stderr, exitCode)}
	}

	type rawChange struct {
		Number   int             `json:"number"`
		ChangeID string          `json:"change_id"`
		ID       string          `json:"id"`
		Project  string          `json:"project"`
		Branch   string          `json:"branch"`
		Subject  string          `json:"subject"`
		Status   string          `json:"status"`
		Owner    json.RawMessage `json:"owner"`
		Updated  string          `json:"updated"`
	}
	var payload struct {
		Changes []rawChange `json:"changes"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		return eventsPollResult{}, &rpcError{Code: codeEventResourceError, Message: "invalid incoming JSON: " + err.Error()}
	}

	sort.SliceStable(payload.Changes, func(i, j int) bool {
		return payload.Changes[i].Updated < payload.Changes[j].Updated
	})

	changeKey := func(ch rawChange) string {
		return fmt.Sprintf("%s:%d", firstNonEmpty(ch.ChangeID, ch.ID), ch.Number)
	}
	watermarkFor := func(ch rawChange) string {
		return ch.Updated + "|" + ch.Status
	}

	// Prune watermarks to keys present in the current snapshot so cursor size stays bounded.
	watermarks := make(map[string]string, len(payload.Changes))
	for _, ch := range payload.Changes {
		k := changeKey(ch)
		if prev, ok := cur.Watermarks[k]; ok {
			watermarks[k] = prev
		}
	}

	if !hasCursor && !params.IncludeInitial {
		for _, ch := range payload.Changes {
			watermarks[changeKey(ch)] = watermarkFor(ch)
		}
		return eventsPollResult{
			Events: []eventOccurrence{},
			Cursor: encodeCursor(eventCursor{
				Event:      eventIncomingUpdated,
				Watermarks: watermarks,
			}),
		}, nil
	}

	type changedEntry struct {
		key string
		wm  string
		ch  rawChange
	}
	var changed []changedEntry
	for _, ch := range payload.Changes {
		k := changeKey(ch)
		wm := watermarkFor(ch)
		if prev, ok := watermarks[k]; !ok || prev != wm {
			changed = append(changed, changedEntry{key: k, wm: wm, ch: ch})
		}
	}

	truncated := false
	if params.Limit > 0 && len(changed) > params.Limit {
		truncated = true
		changed = changed[:params.Limit]
	}

	events := make([]eventOccurrence, 0, len(changed))
	ts := e.now().UTC().Format(time.RFC3339)
	for _, item := range changed {
		watermarks[item.key] = item.wm
		evCursor := encodeCursor(eventCursor{
			Event:      eventIncomingUpdated,
			Watermarks: cloneStringMap(watermarks),
		})
		cid := firstNonEmpty(item.ch.ChangeID, item.ch.ID)
		events = append(events, eventOccurrence{
			EventID:   eventID(eventIncomingUpdated, item.key, item.ch.Updated, item.ch.Status),
			Name:      eventIncomingUpdated,
			Timestamp: ts,
			Cursor:    evCursor,
			Data: map[string]any{
				"number":    item.ch.Number,
				"change_id": cid,
				"project":   item.ch.Project,
				"branch":    item.ch.Branch,
				"subject":   item.ch.Subject,
				"status":    item.ch.Status,
				"owner":     extractPersonName(item.ch.Owner),
				"updated":   item.ch.Updated,
			},
		})
	}

	if len(events) == 0 {
		outCursor := params.Cursor
		if !hasCursor || len(watermarks) != len(cur.Watermarks) {
			outCursor = encodeCursor(eventCursor{
				Event:      eventIncomingUpdated,
				Watermarks: watermarks,
			})
		}
		return eventsPollResult{
			Events: events,
			Cursor: outCursor,
		}, nil
	}

	return eventsPollResult{
		Events:    events,
		Cursor:    events[len(events)-1].Cursor,
		Truncated: truncated,
	}, nil
}

func capSeenIDs(ids []string) []string {
	if len(ids) <= maxSeenCommentIDs {
		return ids
	}
	return ids[len(ids)-maxSeenCommentIDs:]
}

func cloneStringMap(src map[string]string) map[string]string {
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func extractPersonName(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		_ = json.Unmarshal(trimmed, &s)
		return s
	}
	var obj struct {
		Name     string `json:"name"`
		Email    string `json:"email"`
		Username string `json:"username"`
	}
	_ = json.Unmarshal(trimmed, &obj)
	return firstNonEmpty(obj.Name, obj.Email, obj.Username)
}

func canonicalJSONDigest(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	var v any
	_ = json.Unmarshal(trimmed, &v)
	b, _ := json.Marshal(v)
	return sha256Hex(string(b))
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func eventID(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return "evt_" + hex.EncodeToString(h.Sum(nil))[:16]
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstNonZero(values ...int) int {
	for _, v := range values {
		if v != 0 {
			return v
		}
	}
	return 0
}
