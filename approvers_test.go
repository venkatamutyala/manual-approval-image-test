package main

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-github/v93/github"
)

func TestDeduplicateUsers(t *testing.T) {
	testCases := []struct {
		name     string
		input    []string
		expected []string
	}{
		{
			name:     "with_duplicate_user",
			input:    []string{"first", "second", "first"},
			expected: []string{"first", "second"},
		},
		{
			name:     "differs_only_in_case",
			input:    []string{"alice", "bob", "Alice", "ALICE"},
			expected: []string{"alice", "bob"},
		},
		{
			name:     "without_duplicate_user",
			input:    []string{"first", "second"},
			expected: []string{"first", "second"},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := deduplicateUsers(testCase.input)
			if !reflect.DeepEqual(testCase.expected, actual) {
				t.Fatalf(
					"unequal depulicated: expected %v actual %v",
					testCase.expected,
					actual,
				)
			}
		})
	}
}

// One person listed twice with different case must not meet a minimum of 2.
func TestSameApproverDifferentCaseCountsOnce(t *testing.T) {
	approvers := deduplicateUsers([]string{"alice", "Alice", "bob"})
	comment := func(user string) *github.IssueComment {
		return &github.IssueComment{User: &github.User{Login: new(user)}, Body: new("approved")}
	}
	got, err := approvalFromComments([]*github.IssueComment{comment("alice"), comment("ALICE")}, approvers, 2, false, nil)
	if err != nil || got.status != approvalStatusPending {
		t.Fatalf("got %s, error %v; want Pending", got.status, err)
	}
}

func TestCheckApproverEntries(t *testing.T) {
	testCases := []struct {
		entries  []string
		wantErrs int
	}{
		{[]string{"alice", "org-team", "team.name", "a_b", "my-app[bot]"}, 0},
		{[]string{"alice bob"}, 1},
		{[]string{"alice\nbob", "@carol", "org/team"}, 3},
		{nil, 1},
	}
	for _, tc := range testCases {
		if got := checkApproverEntries(tc.entries); len(got) != tc.wantErrs {
			t.Errorf("%q: got %d errors %v, want %d", tc.entries, len(got), got, tc.wantErrs)
		}
	}
}

func TestRetrieveApproversExcludesInitiatorFromTeams(t *testing.T) {
	f, apprv := newFakeEnv(t, nil)
	f.teams = map[string][]string{"devs": {"Alice", "bob"}}
	got, excluded, err := retrieveApprovers(waitCtx(t), apprv.client, "owner", "owner", "repo", []string{"devs", "carol", "alice"}, "alice", true)
	if err != nil || !slices.Equal(got, []string{"bob", "carol"}) || !excluded {
		t.Fatalf("got %v excluded=%t, want [bob carol] excluded=true", got, excluded)
	}
}

func TestLoadEnvironmentReportsAllFormatErrorsBeforeAPICalls(t *testing.T) {
	keepWords(t)
	f := setFakeEnv(t, map[string]string{
		envVarApprovers:              "alice bob",
		envVarMinimumApprovals:       "-1",
		envVarFailOnDenial:           "sometimes",
		envVarPollingIntervalSeconds: "0",
	})
	_, _, err := loadEnvironment(waitCtx(t))
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{`approver "alice bob"`, `minimum-approvals must be a whole number of 0 or more, got "-1"`, `fail-on-denial must be true or false`, `polling-interval-seconds must be a whole number of 1 or more`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) != 0 {
		t.Fatalf("got requests %v, want none", f.requests)
	}
}

func TestLoadEnvironmentRejectsUnreachableMinimum(t *testing.T) {
	testCases := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{"case duplicate", map[string]string{envVarApprovers: "login1,Login1", envVarMinimumApprovals: "2"}, "minimum-approvals is 2 but there are only 1 approver(s) (login1)"},
		{"initiator excluded", map[string]string{envVarApprovers: "login1", "GITHUB_ACTOR": "LOGIN1", envVarExcludeWorkflowInitiatorAsApprover: "true"}, "no approvers left after excluding the workflow initiator LOGIN1"},
		{"only commas", map[string]string{envVarApprovers: " , ,"}, "input approvers has no names"},
		{"empty", map[string]string{envVarApprovers: ""}, "input approvers has no names"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			keepWords(t)
			setFakeEnv(t, tc.env)
			_, _, err := loadEnvironment(waitCtx(t))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got error %v, want %q", err, tc.wantErr)
			}
		})
	}
}

// Outside action.yaml's default, an unset exclude flag used to be a parse error.
func TestUnsetExcludeInitiatorMeansFalse(t *testing.T) {
	keepWords(t)
	setFakeEnv(t, map[string]string{"GITHUB_ACTOR": "login1"})
	setOrUnset(t, envVarExcludeWorkflowInitiatorAsApprover, "")
	apprv, _, err := loadEnvironment(waitCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(apprv.issueApprovers, []string{"login1"}) {
		t.Fatalf("got approvers %v, want the initiator kept", apprv.issueApprovers)
	}
}

func TestLoadEnvironmentAcceptsValidInputs(t *testing.T) {
	keepWords(t)
	setFakeEnv(t, map[string]string{envVarApprovers: " login1 , login2,", envVarMinimumApprovals: " 2 ", envVarFailOnDenial: "true"})
	apprv, interval, err := loadEnvironment(waitCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(apprv.issueApprovers, []string{"login1", "login2"}) || apprv.minimumApprovals != 2 || interval != defaultPollingInterval {
		t.Fatalf("got approvers %v, minimum %d, interval %s", apprv.issueApprovers, apprv.minimumApprovals, interval)
	}
}

func TestNonTeamApproverMustBeAssignable(t *testing.T) {
	f, apprv := newFakeEnv(t, nil)
	f.teams = map[string][]string{"devs": {"outsider"}}
	f.assignable = []string{"Alice"}
	got, _, err := retrieveApprovers(waitCtx(t), apprv.client, "owner", "owner", "repo", []string{"devs", "alice", "release-team", "my-app[bot]"}, "", false)
	if err == nil || !strings.Contains(err.Error(), `approver "release-team" isn't a team in owner that the token can read, nor a user who can be assigned issues in owner/repo`) {
		t.Fatalf("got error %v, want release-team rejected", err)
	}
	// Team members and bots aren't checked; alice matches Alice.
	if !slices.Equal(got, []string{"outsider", "alice", "my-app[bot]"}) {
		t.Fatalf("got approvers %v", got)
	}
}

func TestAssigneeListFailureFailsClosed(t *testing.T) {
	f, apprv := newFakeEnv(t, nil)
	f.assignableStatus = http.StatusInternalServerError
	if _, _, err := retrieveApprovers(waitCtx(t), apprv.client, "owner", "owner", "repo", []string{"alice"}, "", false); err == nil || !strings.Contains(err.Error(), "couldn't list who can be assigned issues in owner/repo") {
		t.Fatalf("got %v, want the list failure", err)
	}
}

func TestRunRejectsUnknownApproverBeforeCreatingIssue(t *testing.T) {
	keepWords(t)
	var f *fakeAPI
	out := captureStdout(t, func() {
		f = runWithFake(t, map[string]string{envVarApprovers: "release-team"}, func(f *fakeAPI) { f.assignable = []string{} })
	})
	if got := f.writes(); len(got) != 0 {
		t.Fatalf("got writes %v, want no issue", got)
	}
	if !strings.Contains(out, `::error::approver "release-team" isn't a team in owner`) {
		t.Fatalf("output lacks the approver error:\n%s", out)
	}
}

// The check uses the repository the issue is opened in, not the workflow's.
func TestAssignableCheckUsesTargetRepo(t *testing.T) {
	f, apprv := newFakeEnv(t, nil)
	f.assignable = []string{}
	if _, _, err := retrieveApprovers(waitCtx(t), apprv.client, "owner", "other", "target", []string{"alice"}, "", false); err == nil || !strings.Contains(err.Error(), "other/target") {
		t.Fatalf("got %v, want a check against other/target", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Contains(f.requests, "GET /repos/other/target/assignees") {
		t.Fatalf("got requests %v", f.requests)
	}
}
