package main

import (
	"slices"
	"strings"
	"testing"
)

func TestReadListDropsEmptyEntries(t *testing.T) {
	t.Setenv(envVarAdditionalApprovedWords, " shipit, ,lgtm2,")
	if got := readList(envVarAdditionalApprovedWords); !slices.Equal(got, []string{"shipit", "lgtm2"}) {
		t.Fatalf("got %q", got)
	}
}

func TestCheckWords(t *testing.T) {
	testCases := []struct {
		name             string
		approved, denied []string
		wantErr          string
	}{
		{name: "custom words", approved: []string{"shipit", "+1"}, denied: []string{"nope"}},
		{name: "only punctuation", approved: []string{".!"}, wantErr: "only punctuation"},
		{name: "line break", denied: []string{"stop\nnow"}, wantErr: "line break"},
		{name: "case clash with a built-in deny word", approved: []string{"No"}, wantErr: `"No" is an approve word and "no" is a deny word`},
		{name: "clash under Unicode case folding", denied: []string{"yeſ"}, wantErr: `"yes" is an approve word and "yeſ" is a deny word`},
		{name: "clash ignoring trailing punctuation", denied: []string{"approve!"}, wantErr: `"approve" is an approve word and "approve!" is a deny word`},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkWords(slices.Concat(approvedWords, tc.approved), slices.Concat(deniedWords, tc.denied))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got error %v, want one containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestWordsMatchLiterally(t *testing.T) {
	old := approvedWords
	approvedWords = []string{".*", "+1"}
	t.Cleanup(func() { approvedWords = old })

	// "." used to approve via the empty word a trailing comma added.
	for body, want := range map[string]bool{".*": true, "+1": true, "anything": false, ".": false} {
		got, err := isApproved(body)
		if err != nil || got != want {
			t.Errorf("isApproved(%q) = %t, %v; want %t", body, got, err, want)
		}
	}
}
