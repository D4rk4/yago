package searchcore

import "testing"

func TestVisibleConditionsRequireEvidence(t *testing.T) {
	cases := []struct {
		name    string
		query   string
		title   string
		snippet string
		want    bool
	}{
		{"phrase present", `"amber lantern"`, "Amber lantern", "", true},
		{"phrase absent", `"amber lantern"`, "amber distant lantern", "", false},
		{"phrase fields", `"amber lantern"`, "amber", "lantern", false},
		{"apostrophe present", `"don't stop"`, "Don't stop", "", true},
		{"apostrophe split", `"don't stop"`, "don t stop", "", false},
		{"literal present", "C# tutorial", "C# tutorial", "", true},
		{"literal absent", "C# tutorial", "C tutorial", "", false},
		{"adjacent present", "HTTP/2 guide", "HTTP 2 guide", "", true},
		{"adjacent absent", "HTTP/2 guide", "HTTP version 2 guide", "", false},
		{"short present", "C tutorial", "C tutorial", "", true},
		{"short symbol only", "C tutorial", "C# tutorial", "", false},
		{"digit present", "copper model 4", "copper model 4", "", true},
		{"digit absent", "copper model 4", "copper model 5", "", false},
		{"excluded phrase absent", `amber -"blue lantern"`, "amber", "", true},
		{"excluded phrase present", `amber -"blue lantern"`, "amber blue lantern", "", false},
		{"excluded literal absent", "amber -C++", "amber", "", true},
		{"excluded literal present", "amber -C++", "amber c++", "", false},
		{"ordinary query unchanged", "amber lantern", "amber", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := RequestWithParsedQuery(Request{Query: tc.query})
			got := ResultSatisfiesVisibleConditions(req, Result{Title: tc.title, Snippet: tc.snippet})
			if got != tc.want {
				t.Fatalf("got %t, want %t", got, tc.want)
			}
		})
	}
}
