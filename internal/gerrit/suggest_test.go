package gerrit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSuggestReviewers(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a/changes/12345/suggest_reviewers" {
			gotQuery = r.URL.RawQuery
			_, _ = w.Write([]byte(")]}'\n" + `[{"account":{"_account_id":5,"name":"Ada"},"count":2},{"group":{"id":"g","name":"team"}}]`))
			return
		}
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	c := NewClientWith(srv.URL, "Basic x", nil)

	got, err := c.SuggestReviewers(context.Background(), "12345", "a b", 3)
	if err != nil || len(got) != 2 || got[0].Account.Name != "Ada" || got[0].Count != 2 || got[1].Group.Name != "team" {
		t.Fatalf("got %+v err %v", got, err)
	}
	if gotQuery != "n=3&q=a+b" {
		t.Fatalf("query = %q", gotQuery)
	}
	if _, err := c.SuggestReviewers(context.Background(), "12345", "x", 0); err != nil || gotQuery != "q=x" {
		t.Fatalf("no limit: query %q err %v", gotQuery, err)
	}
	if _, err := c.SuggestReviewers(context.Background(), "", "x", 0); err == nil {
		t.Fatal("empty change id should fail")
	}
	if _, err := c.SuggestReviewers(context.Background(), "99999", "x", 0); err == nil {
		t.Fatal("server error should fail")
	}
}
