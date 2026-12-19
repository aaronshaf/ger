package gerrit

import (
	"context"
	"fmt"
	"net/http"
	neturl "net/url"
	"strconv"
)

// SuggestedReviewer is one entry returned by GET /a/changes/{id}/suggest_reviewers.
type SuggestedReviewer struct {
	Account *AccountInfo `json:"account,omitempty"`
	Group   *GroupInfo   `json:"group,omitempty"`
	Count   int          `json:"count,omitempty"`
}

// SuggestReviewers returns reviewer and group suggestions matching query.
func (c *Client) SuggestReviewers(ctx context.Context, changeID, query string, limit int) ([]SuggestedReviewer, error) {
	norm, err := NormalizeChangeIdentifier(changeID)
	if err != nil {
		return nil, err
	}
	q := neturl.Values{}
	q.Set("q", query)
	if limit > 0 {
		q.Set("n", strconv.Itoa(limit))
	}
	path := withQuery(fmt.Sprintf("/a/changes/%s/suggest_reviewers", neturl.PathEscape(norm)), q)
	var out []SuggestedReviewer
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}
