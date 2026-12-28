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
		{"english initial stop", "A quick guide", "quick guide", "", true},
		{"english initial pronoun", "I need a lamp", "need lamp", "", true},
		{"cyrillic initial stop", "В каком году", "каком году", "", true},
		{"cyrillic initial preposition", "С чего начать", "чего начать", "", true},
		{"english initial significant", "C copper sailboat", "C copper sailboat", "", true},
		{"english initial symbol", "C copper sailboat", "C# copper sailboat", "", false},
		{"cyrillic initial significant", "Д медный парус", "Д медный парус", "", true},
		{"cyrillic initial symbol", "Д медный парус", "Д# медный парус", "", false},
		{"digit present", "copper model 4", "copper model 4", "", true},
		{"digit absent", "copper model 4", "copper model 5", "", false},
		{"sole short present", "r", "r", "", true},
		{"sole short absent", "r", "other", "", false},
		{"middle digit present", "copper 4 guide", "copper 4 guide", "", true},
		{"middle digit absent", "copper 4 guide", "copper 5 guide", "", false},
		{"final lowercase present", "topic a", "topic a", "", true},
		{"final lowercase absent", "topic a", "topic", "", false},
		{"middle uppercase present", "copper R guide", "copper R guide", "", true},
		{"middle uppercase absent", "copper R guide", "copper guide", "", false},
		{"middle lowercase optional", "copper a guide", "copper guide", "", true},
		{
			"middle uppercase absent when only symbol",
			"copper A guide",
			"copper A# guide",
			"",
			false,
		},
		{"excluded phrase absent", `amber -"blue lantern"`, "amber", "", true},
		{"excluded phrase present", `amber -"blue lantern"`, "amber blue lantern", "", false},
		{"excluded literal absent", "amber -C++", "amber", "", true},
		{"excluded literal present", "amber -C++", "amber c++", "", false},
		{"excluded version present", "amber -1.2.3", "amber 1.2.3", "", false},
		{"excluded version separated", "amber -1.2.3", "amber 1 2 3", "", true},
		{"excluded decimal separated", "amber -10.5", "amber 10 5", "", true},
		{"excluded joined words", "amber -real-time", "amber real time", "", false},
		{"ordinary query unchanged", "amber lantern", "amber", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := RequestWithParsedQuery(Request{Query: tc.query})
			got := ResultSatisfiesVisibleConditions(
				req,
				Result{Title: tc.title, Snippet: tc.snippet},
			)
			if got != tc.want {
				t.Fatalf("got %t, want %t", got, tc.want)
			}
		})
	}
}

func TestVisibleExclusionReadsTheTitleAndTheSnippet(t *testing.T) {
	req := RequestWithParsedQuery(Request{Query: `amber -"blue lantern"`})
	for _, test := range []struct {
		result Result
		want   bool
	}{
		{Result{Title: "amber", Snippet: "blue lantern"}, true},
		{Result{Title: "blue lantern", Snippet: "amber"}, true},
		{Result{Title: "amber blue", Snippet: "lantern"}, false},
	} {
		if got := ResultHasVisibleExclusion(req, test.result); got != test.want {
			t.Fatalf("exclusion of %+v = %t, want %t", test.result, got, test.want)
		}
	}
}
