package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-github/v93/github"
)

// fakeAPI serves issue 1 in owner/repo. list answers comment polls (n starts at 1).
type fakeAPI struct {
	t            *testing.T
	list         func(n int, w http.ResponseWriter, r *http.Request)
	mu           sync.Mutex
	polls        int
	requests     []string
	posted       []string
	failComments int // fail this many comment POSTs first
	closeDelay   time.Duration
	issueState   string
	teams        map[string][]string // team slug -> member logins
	onCreate     func(body string)
	// assignable lists who can be assigned issues; nil means the default test logins.
	assignable       []string
	assignableStatus int // if set, the assignees list returns this status
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	f.mu.Lock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path)
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/repos/owner/repo/issues/1/comments":
		f.polls++
		n := f.polls
		f.mu.Unlock()
		f.list(n, w, r)
		return
	case r.Method == http.MethodPost && r.URL.Path == "/repos/owner/repo/issues/1/comments":
		var c github.IssueCommentRequest
		_ = json.NewDecoder(r.Body).Decode(&c)
		f.posted = append(f.posted, c.Body)
		if f.failComments > 0 {
			f.failComments--
			f.mu.Unlock()
			http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprintf(w, `{"id":%d}`, len(f.posted))
	case r.Method == http.MethodPatch && r.URL.Path == "/repos/owner/repo/issues/1":
		if delay := f.closeDelay; delay > 0 {
			f.mu.Unlock()
			// The server only notices the client hanging up once the body is read.
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-r.Context().Done():
				return
			case <-time.After(delay):
			}
			f.mu.Lock()
		}
		f.issueState = "closed"
		_, _ = fmt.Fprint(w, `{}`)
	case r.Method == http.MethodGet && r.URL.Path == "/repos/owner/repo/issues/1":
		// Forgejo-shaped: repository.owner is a string.
		_, _ = fmt.Fprintf(w, `{"number":1,"state":%q,"repository":{"owner":"owner"}}`, f.issueState)
	case r.Method == http.MethodPost && r.URL.Path == "/repos/owner/repo/issues":
		if f.onCreate != nil {
			var req github.CreateIssueRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.onCreate(req.GetBody())
		}
		_, _ = fmt.Fprint(w, `{"number":1,"html_url":"https://github.example.com/owner/repo/issues/1","created_at":"2026-12-20T15:00:00Z"}`)
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/assignees"):
		if f.assignableStatus != 0 {
			w.WriteHeader(f.assignableStatus)
			break
		}
		logins := f.assignable
		if logins == nil {
			logins = []string{"login1", "login2", "login3", "alice", "bob", "carol"}
		}
		users := make([]*github.User, 0, len(logins))
		for _, l := range logins {
			users = append(users, &github.User{Login: new(l)})
		}
		_ = json.NewEncoder(w).Encode(users)
	case strings.HasPrefix(r.URL.Path, "/orgs/owner/teams/"):
		slug := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/orgs/owner/teams/"), "/members")
		members, ok := f.teams[slug]
		if !ok {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			break
		}
		users := make([]*github.User, 0, len(members))
		for _, m := range members {
			users = append(users, &github.User{Login: new(m)})
		}
		_ = json.NewEncoder(w).Encode(users)
	default:
		f.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", http.StatusNotFound)
	}
	f.mu.Unlock()
}

// state reads the fake's counters under its lock (the race detector can't see
// the HTTP round trip as synchronisation).
func (f *fakeAPI) state() (polls int, posted []string, issueState string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.polls, append([]string(nil), f.posted...), f.issueState
}

// writes returns the non-poll requests in order.
func (f *fakeAPI) writes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.requests {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, r)
		}
	}
	return out
}

func newFakeEnv(t *testing.T, list func(n int, w http.ResponseWriter, r *http.Request)) (*fakeAPI, *approvalEnvironment) {
	t.Helper()
	f := &fakeAPI{t: t, list: list, issueState: "open"}
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	client, err := github.NewClient(github.WithHTTPClient(server.Client()), github.WithURLs(new(server.URL), nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_OUTPUT", filepath.Join(t.TempDir(), "output"))
	return f, &approvalEnvironment{
		client: client, targetRepoOwner: "owner", targetRepoName: "repo", approvalIssueNumber: 1,
		issueApprovers: []string{"login1"}, failOnDenial: true,
	}
}

func writeComments(t *testing.T, w http.ResponseWriter, bodies ...string) {
	comments := make([]*github.IssueComment, 0, len(bodies))
	for i, body := range bodies {
		comments = append(comments, &github.IssueComment{ID: new(int64(i + 100)), User: &github.User{Login: new("login1")}, Body: new(body)})
	}
	if err := json.NewEncoder(w).Encode(comments); err != nil {
		t.Error(err)
	}
}

func readOutput(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(os.Getenv("GITHUB_OUTPUT"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func waitCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestOutcomeExitCode(t *testing.T) {
	testCases := []struct {
		outcome      outcome
		failOnDenial bool
		want         int
	}{
		{outcomeApproved, true, 0},
		{outcomeApproved, false, 0},
		{outcomeDenied, true, 1},
		{outcomeDenied, false, 0},
		{outcomeCancelled, false, 1},
		{outcomeError, false, 1},
	}
	for _, tc := range testCases {
		if got := tc.outcome.exitCode(tc.failOnDenial); got != tc.want {
			t.Errorf("%s with fail-on-denial=%t: exit %d, want %d", tc.outcome, tc.failOnDenial, got, tc.want)
		}
	}
}

func TestWaitRetriesFailedPolls(t *testing.T) {
	f, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) {
		if n < maxFailedPolls {
			http.Error(w, `{"message":"unavailable"}`, http.StatusBadGateway)
			return
		}
		writeComments(t, w, "approved")
	})
	if d := apprv.waitForDecision(waitCtx(t), time.Millisecond); d.outcome != outcomeApproved {
		t.Fatalf("got %s, want approved", d.outcome)
	}
	if polls(f) != maxFailedPolls {
		t.Fatalf("got %d polls, want %d", polls(f), maxFailedPolls)
	}
}

func TestSuccessfulPollResetsFailureCount(t *testing.T) {
	_, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) {
		switch {
		case n == 2:
			writeComments(t, w)
		case n <= maxFailedPolls+1:
			http.Error(w, `{"message":"unavailable"}`, http.StatusBadGateway)
		default:
			writeComments(t, w, "approved")
		}
	})
	if d := apprv.waitForDecision(waitCtx(t), time.Millisecond); d.outcome != outcomeApproved {
		t.Fatalf("got %s, want approved: failures around a good poll aren't in a row", d.outcome)
	}
}

func TestAPIErrorFailsEvenWithoutFailOnDenial(t *testing.T) {
	f, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"unavailable"}`, http.StatusInternalServerError)
	})
	apprv.failOnDenial = false
	ctx := waitCtx(t)
	d := apprv.waitForDecision(ctx, time.Millisecond)
	if d.outcome != outcomeError || polls(f) != maxFailedPolls {
		t.Fatalf("got %s after %d polls, want error after %d", d.outcome, polls(f), maxFailedPolls)
	}
	if code := apprv.finish(ctx, d); code != 1 {
		t.Fatalf("got exit %d, want 1", code)
	}
	if out := readOutput(t); !strings.Contains(out, "approval-status=error") {
		t.Fatalf("output %q lacks approval-status=error", out)
	}
	want := []string{"PATCH /repos/owner/repo/issues/1", "POST /repos/owner/repo/issues/1/comments"}
	if got := f.writes(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got writes %v, want %v (close before comment)", got, want)
	}
	if !strings.Contains(posted(f)[0], "failed with an error") {
		t.Fatalf("closing comment %q doesn't report the error", posted(f)[0])
	}
}

func TestWaitRateLimitIsNotAFailure(t *testing.T) {
	f, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) {
		if n <= 2*maxFailedPolls {
			w.Header().Set("X-RateLimit-Limit", "5000")
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", fmt.Sprint(time.Now().Add(-5*time.Second).Unix()))
			http.Error(w, `{"message":"API rate limit exceeded"}`, http.StatusForbidden)
			return
		}
		writeComments(t, w, "approved")
	})
	if d := apprv.waitForDecision(waitCtx(t), time.Millisecond); d.outcome != outcomeApproved {
		t.Fatalf("got %s after %d polls, want approved", d.outcome, polls(f))
	}
}

func TestListCommentsUsesETag(t *testing.T) {
	last := 2 * maxFailedPolls
	f, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) {
		switch {
		case n == 1:
			w.Header().Set("ETag", `W/"one"`)
			writeComments(t, w)
		case n < last:
			if got := r.Header.Get("If-None-Match"); got != `W/"one"` {
				t.Errorf("poll %d sent If-None-Match %q", n, got)
			}
			w.WriteHeader(http.StatusNotModified)
		default:
			writeComments(t, w, "approved")
		}
	})
	if d := apprv.waitForDecision(waitCtx(t), time.Millisecond); d.outcome != outcomeApproved || polls(f) != last {
		t.Fatalf("got %s after %d polls, want approved after %d (a 304 isn't a failure)", d.outcome, polls(f), last)
	}
}

func TestListCommentsSkipsETagForFullPage(t *testing.T) {
	_, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) {
		if n == 2 && r.Header.Get("If-None-Match") != "" {
			t.Errorf("sent If-None-Match after a full page")
		}
		w.Header().Set("ETag", `W/"full"`)
		writeComments(t, w, make([]string, 100)...)
	})
	ctx := waitCtx(t)
	for range 2 {
		if _, err := apprv.listIssueComments(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCancelDuringRequestClosesIssue(t *testing.T) {
	started := make(chan struct{})
	f, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(waitCtx(t))
	go func() {
		<-started
		cancel()
	}()
	d := apprv.waitForDecision(ctx, time.Millisecond)
	if d.outcome != outcomeCancelled {
		t.Fatalf("got %s, want cancelled", d.outcome)
	}
	if code := apprv.finish(ctx, d); code != 1 {
		t.Fatalf("got exit %d, want 1", code)
	}
	if got := f.writes(); len(got) != 2 || issueState(f) != "closed" || posted(f)[0] != "Workflow cancelled, closing issue." {
		t.Fatalf("got writes %v, comments %q, state %s", got, posted(f), issueState(f))
	}
}

func TestCleanupAfterCancelIsBounded(t *testing.T) {
	old := cancelledCallTimeout
	cancelledCallTimeout = 50 * time.Millisecond
	t.Cleanup(func() { cancelledCallTimeout = old })

	f, apprv := newFakeEnv(t, nil)
	f.mu.Lock()
	f.closeDelay = time.Minute
	f.mu.Unlock()
	ctx, cancel := context.WithCancel(waitCtx(t))
	cancel()
	start := time.Now()
	if code := apprv.finish(ctx, decision{outcome: outcomeCancelled}); code != 1 {
		t.Fatalf("got exit %d, want 1", code)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("cleanup took %s", elapsed)
	}
	if got := posted(f); len(got) != 1 {
		t.Fatalf("got comments %q, want the cancel comment after the hung close", got)
	}
}

func TestCleanupWithoutCancelWaitsForSlowAPI(t *testing.T) {
	old := cancelledCallTimeout
	cancelledCallTimeout = 50 * time.Millisecond
	t.Cleanup(func() { cancelledCallTimeout = old })

	f, apprv := newFakeEnv(t, nil)
	f.mu.Lock()
	f.closeDelay = 200 * time.Millisecond
	f.mu.Unlock()
	if code := apprv.finish(waitCtx(t), decision{outcome: outcomeApproved}); code != 0 {
		t.Fatalf("got exit %d, want 0", code)
	}
	if issueState(f) != "closed" {
		t.Fatal("a slow close was cut off without a cancel")
	}
}

func TestCancelDuringNormalCleanupShortensIt(t *testing.T) {
	old := cancelledCallTimeout
	cancelledCallTimeout = 50 * time.Millisecond
	t.Cleanup(func() { cancelledCallTimeout = old })

	f, apprv := newFakeEnv(t, nil)
	f.mu.Lock()
	f.closeDelay = time.Minute
	f.mu.Unlock()
	ctx, cancel := context.WithCancel(waitCtx(t))
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	apprv.finish(ctx, decision{outcome: outcomeApproved})
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("cleanup took %s after a cancel", elapsed)
	}
	if got := posted(f); len(got) != 1 {
		t.Fatalf("got comments %q, want the approval comment", got)
	}
}

func TestFailedClosingCommentStillApproved(t *testing.T) {
	f, apprv := newFakeEnv(t, nil)
	f.mu.Lock()
	f.failComments = 1
	f.mu.Unlock()
	if code := apprv.finish(waitCtx(t), decision{outcome: outcomeApproved}); code != 0 {
		t.Fatalf("got exit %d, want 0", code)
	}
	if out := readOutput(t); !strings.Contains(out, "approval-status=approved") {
		t.Fatalf("output %q lacks approval-status=approved", out)
	}
}

func TestClosedIssueMeansDenial(t *testing.T) {
	f, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) {
		writeComments(t, w)
	})
	apprv.closeIssueMeansDenial = true
	f.mu.Lock()
	f.issueState = "closed"
	f.mu.Unlock()
	ctx := waitCtx(t)
	d := apprv.waitForDecision(ctx, time.Millisecond)
	if d.outcome != outcomeDenied || !d.issueClosed || polls(f) != issueStateCheckEvery {
		t.Fatalf("got %+v after %d polls, want closed denial after %d", d, polls(f), issueStateCheckEvery)
	}
	apprv.finish(ctx, d)
	want := []string{"POST /repos/owner/repo/issues/1/comments"}
	if got := f.writes(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got writes %v, want %v (no second close)", got, want)
	}
	if posted(f)[0] != "Issue was closed without approval. Treating closure as denial and failing workflow." {
		t.Fatalf("got comment %q", posted(f)[0])
	}
}

// setFakeEnv points the action's inputs at a fake API (fail-on-denial false).
func setFakeEnv(t *testing.T, env map[string]string, setup ...func(*fakeAPI)) *fakeAPI {
	t.Helper()
	f := &fakeAPI{t: t, issueState: "open"}
	for _, s := range setup {
		s(f)
	}
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	base := map[string]string{
		"GITHUB_API_URL":                         server.URL,
		"GITHUB_REPOSITORY":                      "owner/repo",
		"GITHUB_REPOSITORY_OWNER":                "owner",
		"GITHUB_RUN_ID":                          "1",
		"GITHUB_OUTPUT":                          filepath.Join(t.TempDir(), "output"),
		envVarToken:                              "fake-token",
		envVarApprovers:                          "login1",
		envVarExcludeWorkflowInitiatorAsApprover: "false",
		envVarFailOnDenial:                       "false",
	}
	maps.Copy(base, env)
	for k, v := range base {
		t.Setenv(k, v)
	}
	setOrUnset(t, "GITHUB_SERVER_URL", "")
	return f
}

// runWithFake runs the action against a fake API and checks the exit code is 1.
func runWithFake(t *testing.T, env map[string]string, setup ...func(*fakeAPI)) *fakeAPI {
	t.Helper()
	f := setFakeEnv(t, env, setup...)
	if code := run(waitCtx(t)); code != 1 {
		t.Fatalf("got exit %d, want 1", code)
	}
	return f
}

// keepWords restores the package word lists after a test that loads inputs.
func keepWords(t *testing.T) {
	approved, denied := approvedWords, deniedWords
	t.Cleanup(func() { approvedWords, deniedWords = approved, denied })
}

func TestLoadEnvironmentUsesAdditionalWords(t *testing.T) {
	keepWords(t)
	setFakeEnv(t, map[string]string{envVarAdditionalApprovedWords: "shipit", envVarAdditionalDeniedWords: "nope"})
	if _, _, err := loadEnvironment(waitCtx(t)); err != nil {
		t.Fatal(err)
	}
	approved, _ := isApproved("shipit")
	denied, _ := isDenied("nope")
	if !approved || !denied {
		t.Fatalf("got approved=%t denied=%t, want both true", approved, denied)
	}
}

func TestRunRejectsConflictingWordsBeforeCreatingIssue(t *testing.T) {
	keepWords(t)
	var f *fakeAPI
	out := captureStdout(t, func() { f = runWithFake(t, map[string]string{envVarAdditionalApprovedWords: "No"}) })
	if got := f.writes(); len(got) != 0 {
		t.Fatalf("got writes %v, want none", got)
	}
	if !strings.Contains(out, `::error::"No" is an approve word`) {
		t.Fatalf("output %q lacks the clash error", out)
	}
}

func TestPrintErrorEscapes(t *testing.T) {
	out := captureStdout(t, func() { printError(errors.New("100% bad\r\n::add-mask::x")) })
	want := "::error::100%25 bad%0D\n::error::::add-mask::x\n"
	if out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}

func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	func() {
		defer func() { os.Stdout = old }()
		f()
	}()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestRunClosesIssueWhenBodyCommentFails(t *testing.T) {
	f := runWithFake(t, map[string]string{envVarIssueBody: "extra context"}, func(f *fakeAPI) { f.failComments = 1 })
	want := []string{
		"POST /repos/owner/repo/issues",
		"POST /repos/owner/repo/issues/1/comments",
		"PATCH /repos/owner/repo/issues/1",
		"POST /repos/owner/repo/issues/1/comments",
	}
	if got := f.writes(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got writes %v, want %v", got, want)
	}
	if out := readOutput(t); !strings.Contains(out, "approval-status=error") {
		t.Fatalf("output %q lacks approval-status=error", out)
	}
}

func polls(f *fakeAPI) int         { n, _, _ := f.state(); return n }
func posted(f *fakeAPI) []string   { _, p, _ := f.state(); return p }
func issueState(f *fakeAPI) string { _, _, s := f.state(); return s }

func TestDescribeAPIError(t *testing.T) {
	resp := &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{"X-Github-Request-Id": {"ABCD:1234"}}, Request: &http.Request{Method: "GET", URL: mustParseURL(t, "https://api.github.com/repos/o/r/issues/1/comments")}}
	got := describeAPIError(&github.ErrorResponse{Response: resp, Message: "Bad credentials"})
	for _, want := range []string{"Bad credentials", "request id ABCD:1234", "expired or revoked"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
}

func TestFailedOutputWriteBecomesError(t *testing.T) {
	f, apprv := newFakeEnv(t, nil)
	t.Setenv("GITHUB_OUTPUT", t.TempDir()) // a directory can't be opened for writing
	if code := apprv.finish(waitCtx(t), decision{outcome: outcomeApproved}); code != 1 {
		t.Fatalf("got exit %d, want 1", code)
	}
	if got := posted(f); len(got) != 1 || !strings.Contains(got[0], "failed with an error") || issueState(f) != "closed" {
		t.Fatalf("got comments %q and state %s, want a closed issue with the error comment", got, issueState(f))
	}
}

func TestRunClosesIssueWhenIssueOutputsFail(t *testing.T) {
	f := runWithFake(t, map[string]string{"GITHUB_OUTPUT": t.TempDir()})
	want := []string{"POST /repos/owner/repo/issues", "PATCH /repos/owner/repo/issues/1", "POST /repos/owner/repo/issues/1/comments"}
	if got := f.writes(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got writes %v, want %v", got, want)
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func approvalComment(id int64, login, body string, created, updated time.Time) *github.IssueComment {
	return &github.IssueComment{
		ID: new(id), User: &github.User{Login: new(login)}, Body: new(body),
		HTMLURL:   new(fmt.Sprintf("https://github.example.com/owner/repo/issues/1#issuecomment-%d", id)),
		CreatedAt: &github.Timestamp{Time: created}, UpdatedAt: &github.Timestamp{Time: updated},
	}
}

func TestApprovedByListsEachApproverOnce(t *testing.T) {
	_, apprv := newFakeEnv(t, nil)
	apprv.issueApprovers = []string{"Login1", "login2", "login3"}
	apprv.minimumApprovals = 2
	created := time.Date(2026, 12, 20, 15, 4, 5, 0, time.UTC)
	comments := []*github.IssueComment{
		approvalComment(1, "login1", "approve", created, created),
		approvalComment(2, "LOGIN1", "approve", created, created),
		approvalComment(3, "login2", "lgtm", created, created.Add(time.Minute)),
	}
	got, err := approvalFromComments(comments, apprv.issueApprovers, apprv.minimumApprovals, false, nil)
	if err != nil || got.status != approvalStatusApproved {
		t.Fatalf("got %+v, %v", got, err)
	}
	out := captureStdout(t, func() { apprv.finish(waitCtx(t), decision{outcome: outcomeApproved, tally: got}) })
	if o := readOutput(t); !strings.Contains(o, "approved-by=Login1,login2") || !strings.Contains(o, "approval-comment=lgtm") {
		t.Fatalf("output %q lacks approved-by=Login1,login2 or the approving comment", o)
	}
	for _, want := range []string{
		"Approval 1 of 2: Login1 at 2026-12-20 15:04:05 UTC (https://github.example.com/owner/repo/issues/1#issuecomment-1)",
		"Approval 2 of 2: login2 at 2026-12-20 15:04:05 UTC (https://github.example.com/owner/repo/issues/1#issuecomment-3), edited 2026-12-20 15:05:05 UTC",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "issuecomment-1), edited") {
		t.Errorf("unedited comment marked as edited:\n%s", out)
	}
}

func TestApprovedByEmptyUnlessApproved(t *testing.T) {
	for _, o := range []outcome{outcomeDenied, outcomeCancelled, outcomeError} {
		t.Run(string(o), func(t *testing.T) {
			_, apprv := newFakeEnv(t, nil)
			partial := tally{approvals: []approval{{approver: "login1", comment: approvalComment(1, "login1", "approve", time.Now(), time.Now())}}}
			apprv.finish(waitCtx(t), decision{outcome: o, tally: partial})
			if out := readOutput(t); !slices.Contains(strings.Split(out, "\n"), "approved-by=") {
				t.Fatalf("output %q: want an empty approved-by", out)
			}
		})
	}
}

func TestDenialIsLogged(t *testing.T) {
	_, apprv := newFakeEnv(t, nil)
	created := time.Date(2026, 12, 20, 15, 4, 5, 0, time.UTC)
	got, err := approvalFromComments([]*github.IssueComment{approvalComment(7, "login1", "deny", created, created)}, apprv.issueApprovers, 0, false, nil)
	if err != nil || got.status != approvalStatusDenied {
		t.Fatalf("got %+v, %v", got, err)
	}
	out := captureStdout(t, func() { apprv.finish(waitCtx(t), decision{outcome: outcomeDenied, tally: got}) })
	if want := "Denied by login1 at 2026-12-20 15:04:05 UTC (https://github.example.com/owner/repo/issues/1#issuecomment-7)"; !strings.Contains(out, want) {
		t.Fatalf("log lacks %q:\n%s", want, out)
	}
}

func TestHeartbeatShowsApprovalsSoFar(t *testing.T) {
	_, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) {
		writeComments(t, w, "approved")
	})
	apprv.issueApprovers = []string{"login1", "login2"}
	apprv.approvalIssue = &github.Issue{HTMLURL: new("https://github.example.com/owner/repo/issues/1")}
	if d, err := apprv.poll(waitCtx(t), 0); err != nil || d.outcome != "" {
		t.Fatalf("got %+v, %v; want still pending", d, err)
	}
	out := captureStdout(t, apprv.heartbeat)
	if want := "Still waiting for approval: 1 of 2 approvals (login1): https://github.example.com/owner/repo/issues/1"; !strings.Contains(out, want) {
		t.Fatalf("got %q, want %q", out, want)
	}
}

func TestTimeoutEndsAsTimedOut(t *testing.T) {
	f, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) { writeComments(t, w) })
	apprv.failOnDenial = false
	apprv.deadline = time.Now().Add(50 * time.Millisecond)
	ctx := waitCtx(t)
	d := apprv.waitForDecision(ctx, 5*time.Millisecond)
	if d.outcome != outcomeTimedOut {
		t.Fatalf("got %s, want timed-out", d.outcome)
	}
	if code := apprv.finish(ctx, d); code != 1 {
		t.Fatalf("got exit %d, want 1", code)
	}
	if out := readOutput(t); !strings.Contains(out, "approval-status=timed-out") {
		t.Fatalf("output %q lacks approval-status=timed-out", out)
	}
	if got := posted(f); len(got) != 1 || !strings.Contains(got[0], "No decision before the deadline") || issueState(f) != "closed" {
		t.Fatalf("got comments %q, state %s", got, issueState(f))
	}
}

func TestFinalPollAtDeadlineFindsDecision(t *testing.T) {
	var deadline time.Time
	_, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) {
		if time.Now().Before(deadline) {
			writeComments(t, w)
			return
		}
		writeComments(t, w, "approved")
	})
	deadline = time.Now().Add(50 * time.Millisecond)
	apprv.deadline = deadline
	// A long interval: the only poll after the deadline is the final one.
	if d := apprv.waitForDecision(waitCtx(t), time.Hour); d.outcome != outcomeApproved {
		t.Fatalf("got %s, want approved from the final poll", d.outcome)
	}
}

func TestCutoffFiltersLateComments(t *testing.T) {
	cutoff := time.Date(2026, 12, 20, 16, 0, 0, 0, time.UTC)
	testCases := []struct {
		name             string
		created, updated time.Time
		want             outcome
	}{
		{"posted after", cutoff.Add(time.Second), cutoff.Add(time.Second), outcomeTimedOut},
		{"edited after", cutoff.Add(-time.Minute), cutoff.Add(time.Second), outcomeTimedOut},
		{"edited before", cutoff.Add(-time.Hour), cutoff.Add(-time.Minute), outcomeApproved},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode([]*github.IssueComment{approvalComment(100, "login1", "approved", tc.created, tc.updated)})
			})
			apprv.cutoff = cutoff
			apprv.deadline = time.Now().Add(30 * time.Millisecond)
			if d := apprv.waitForDecision(waitCtx(t), 5*time.Millisecond); d.outcome != tc.want {
				t.Fatalf("got %s, want %s", d.outcome, tc.want)
			}
		})
	}
}

func TestDeadlineDuringRequestIsTimedOut(t *testing.T) {
	var once sync.Once
	_, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) {
		blocked := false
		once.Do(func() { blocked = true })
		if blocked {
			<-r.Context().Done()
			return
		}
		writeComments(t, w)
	})
	apprv.deadline = time.Now().Add(50 * time.Millisecond)
	if d := apprv.waitForDecision(waitCtx(t), 5*time.Millisecond); d.outcome != outcomeTimedOut {
		t.Fatalf("got %s, want timed-out", d.outcome)
	}
}

func TestCancelBeforeDeadlineIsCancelled(t *testing.T) {
	_, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) { writeComments(t, w) })
	apprv.deadline = time.Now().Add(time.Hour)
	ctx, cancel := context.WithCancel(waitCtx(t))
	time.AfterFunc(30*time.Millisecond, cancel)
	if d := apprv.waitForDecision(ctx, 5*time.Millisecond); d.outcome != outcomeCancelled {
		t.Fatalf("got %s, want cancelled", d.outcome)
	}
}

func TestCleanupAfterTimeoutKeepsFullCallTime(t *testing.T) {
	old := cancelledCallTimeout
	cancelledCallTimeout = 50 * time.Millisecond
	t.Cleanup(func() { cancelledCallTimeout = old })

	f, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) { writeComments(t, w) })
	f.mu.Lock()
	f.closeDelay = 200 * time.Millisecond
	f.mu.Unlock()
	apprv.deadline = time.Now().Add(30 * time.Millisecond)
	ctx := waitCtx(t)
	apprv.finish(ctx, apprv.waitForDecision(ctx, 5*time.Millisecond))
	if issueState(f) != "closed" {
		t.Fatal("the close after a timeout was cut to the cancel limit")
	}
}

func TestFinalPollSkipsLocalRateLimit(t *testing.T) {
	var deadline time.Time
	_, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) {
		if n == 1 {
			w.Header().Set("X-RateLimit-Limit", "5000")
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", fmt.Sprint(time.Now().Add(time.Hour).Unix()))
			http.Error(w, `{"message":"API rate limit exceeded"}`, http.StatusForbidden)
			return
		}
		if time.Now().Before(deadline) {
			t.Errorf("poll %d sent before the deadline despite the rate limit", n)
		}
		writeComments(t, w, "approved")
	})
	deadline = time.Now().Add(50 * time.Millisecond)
	apprv.deadline = deadline
	if d := apprv.waitForDecision(waitCtx(t), 5*time.Millisecond); d.outcome != outcomeApproved {
		t.Fatalf("got %s, want approved from the final poll", d.outcome)
	}
}

func TestFinalPollChecksClosedIssue(t *testing.T) {
	f, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) { writeComments(t, w) })
	apprv.closeIssueMeansDenial = true
	f.mu.Lock()
	f.issueState = "closed"
	f.mu.Unlock()
	apprv.deadline = time.Now().Add(20 * time.Millisecond)
	d := apprv.waitForDecision(waitCtx(t), time.Hour)
	if d.outcome != outcomeDenied || !d.issueClosed {
		t.Fatalf("got %+v, want a closed-issue denial from the final poll", d)
	}
}

func TestTimeoutInput(t *testing.T) {
	for raw, want := range map[string]string{"0": "whole number of 1 or more", "1.5": "whole number of 1 or more", "50401": "at most 50400"} {
		t.Run(raw, func(t *testing.T) {
			keepWords(t)
			setFakeEnv(t, map[string]string{envVarTimeoutMinutes: raw})
			if _, _, err := loadEnvironment(waitCtx(t)); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("got %v, want %q", err, want)
			}
		})
	}
	keepWords(t)
	setFakeEnv(t, map[string]string{envVarTimeoutMinutes: " 60 "})
	apprv, _, err := loadEnvironment(waitCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if apprv.timeout != time.Hour {
		t.Fatalf("got timeout %v, want 1h", apprv.timeout)
	}
}

func TestIssueShowsExpiryAndCutoffUsesGitHubTime(t *testing.T) {
	f, apprv := newFakeEnv(t, nil)
	apprv.timeout = time.Hour
	var body string
	f.mu.Lock()
	f.onCreate = func(b string) { body = b }
	f.mu.Unlock()
	if err := apprv.createApprovalIssue(waitCtx(t)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "Expires ") || !strings.Contains(body, "(60 minutes after this request)") {
		t.Fatalf("issue body lacks the expiry:\n%s", body)
	}
	if want := time.Date(2026, 12, 20, 16, 0, 0, 0, time.UTC); !apprv.cutoff.Equal(want) {
		t.Fatalf("got cutoff %s, want issue created_at + 1h = %s", apprv.cutoff, want)
	}
}

func TestTimedOutAfterFailedFinalCheckSaysCountIsStale(t *testing.T) {
	var deadline time.Time
	f, apprv := newFakeEnv(t, func(n int, w http.ResponseWriter, r *http.Request) {
		if time.Now().Before(deadline) {
			writeComments(t, w, "approved")
			return
		}
		http.Error(w, `{"message":"unavailable"}`, http.StatusBadGateway)
	})
	apprv.issueApprovers = []string{"login1", "login2"}
	deadline = time.Now().Add(50 * time.Millisecond)
	apprv.deadline = deadline
	ctx := waitCtx(t)
	d := apprv.waitForDecision(ctx, time.Hour)
	if d.outcome != outcomeTimedOut || !d.countStale || d.countAsOf.IsZero() {
		t.Fatalf("got %+v, want timed-out with a stale count", d)
	}
	out := captureStdout(t, func() { apprv.finish(ctx, d) })
	if got := posted(f); len(got) != 1 || !strings.Contains(got[0], "1 of 2 approvals as of the last successful check at ") {
		t.Fatalf("got comments %q", got)
	}
	if !strings.Contains(out, "Approval 1 of 2: login1") {
		t.Fatalf("log doesn't name the approver before the timeout:\n%s", out)
	}
}

func TestTimedOutWithNoSuccessfulCheckSaysSo(t *testing.T) {
	_, apprv := newFakeEnv(t, nil)
	d := decision{outcome: outcomeTimedOut, countStale: true}
	apprv.deadline = time.Now()
	if got := apprv.closingComment(d); !strings.Contains(got, "approvals couldn't be checked before the deadline") {
		t.Fatalf("got %q", got)
	}
	if got := minutes(time.Minute); got != "1 minute" {
		t.Fatalf("minutes(1m) = %q", got)
	}
}

// docker:// users get no defaults from action.yaml, so the code's defaults must match it.
func TestLoadEnvironmentDefaultsMatchActionYAML(t *testing.T) {
	keepWords(t)
	setFakeEnv(t, map[string]string{envVarFailOnDenial: "", envVarExcludeWorkflowInitiatorAsApprover: ""})
	a, polling, err := loadEnvironment(waitCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if !a.failOnDenial || a.closeIssueMeansDenial || a.allowCommentReasons || a.minimumApprovals != 0 || a.timeout != 0 || polling != 10*time.Second {
		t.Fatalf("got failOnDenial=%t closeIssueMeansDenial=%t allowCommentReasons=%t minimumApprovals=%d timeout=%s polling=%s",
			a.failOnDenial, a.closeIssueMeansDenial, a.allowCommentReasons, a.minimumApprovals, a.timeout, polling)
	}
}
