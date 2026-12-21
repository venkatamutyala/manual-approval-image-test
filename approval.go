package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
)

type approvalEnvironment struct {
	client                *github.Client
	repoFullName          string
	repo                  string
	repoOwner             string
	runID                 int
	approvalIssue         *github.Issue
	approvalIssueNumber   int
	issueBodyCommentIDs   map[int64]struct{}
	issueTitle            string
	issueBody             string
	issueLabels           []string
	issueApprovers        []string
	minimumApprovals      int
	targetRepoOwner       string
	targetRepoName        string
	failOnDenial          bool
	closeIssueMeansDenial bool
	allowCommentReasons   bool
	timeout               time.Duration // 0 means no timeout

	// Set when the issue is created. deadline is on the runner's clock and ends
	// the wait; cutoff is on GitHub's clock and filters comments made after it.
	deadline time.Time
	cutoff   time.Time

	// Comments from the last single-page poll, reused when GitHub answers 304.
	commentsETag   string
	cachedComments []*github.IssueComment
	// For the heartbeat.
	lastRate   github.Rate
	lastTally  tally
	lastPollAt time.Time
}

func newApprovalEnvironment(client *github.Client, repoFullName, repoOwner string, runID int, approvers []string, minimumApprovals int, issueTitle, issueBody string, targetRepoOwner string, targetRepoName string, failOnDenial bool, closeIssueMeansDenial bool, allowCommentReasons bool, issueLabels []string) (*approvalEnvironment, error) {
	repoOwnerAndName := strings.Split(repoFullName, "/")
	if len(repoOwnerAndName) != 2 {
		return nil, fmt.Errorf("repo owner and name in unexpected format: %s", repoFullName)
	}
	repo := repoOwnerAndName[1]

	return &approvalEnvironment{
		client:                client,
		repoFullName:          repoFullName,
		repo:                  repo,
		repoOwner:             repoOwner,
		runID:                 runID,
		issueApprovers:        approvers,
		minimumApprovals:      minimumApprovals,
		issueTitle:            issueTitle,
		issueBody:             issueBody,
		targetRepoOwner:       targetRepoOwner,
		targetRepoName:        targetRepoName,
		failOnDenial:          failOnDenial,
		closeIssueMeansDenial: closeIssueMeansDenial,
		allowCommentReasons:   allowCommentReasons,
		issueLabels:           issueLabels,
	}, nil
}

func (a approvalEnvironment) runURL() string {
	serverUrl := os.Getenv("GITHUB_SERVER_URL")
	if serverUrl == "" {
		serverUrl = "https://github.com"
	}
	return fmt.Sprintf("%s/%s/actions/runs/%d", strings.TrimRight(serverUrl, "/"), a.repoFullName, a.runID)
}

func (a *approvalEnvironment) createApprovalIssue(ctx context.Context) error {
	issueTitle := fmt.Sprintf("Manual approval required for workflow run %d", a.runID)

	if a.issueTitle != "" {
		issueTitle = a.issueTitle
	}

	approversBody := ""
	for _, approver := range a.issueApprovers {
		approversBody = fmt.Sprintf("%s> * @%s\n", approversBody, approver)
	}

	issueBody := fmt.Sprintf(`> Workflow is pending manual review.
> URL: %s

> [!IMPORTANT]
> Required approvers: 
%s

> [!TIP]
> Respond %s to continue workflow or %s to cancel.`,
		a.runURL(),
		approversBody,
		formatAcceptedWords(approvedWords),
		formatAcceptedWords(deniedWords),
	)

	issueBody = fmt.Sprintf(">[!NOTE]\n%s", issueBody)

	if a.timeout > 0 {
		a.deadline = time.Now().Add(a.timeout)
		issueBody += fmt.Sprintf("\n\n> [!WARNING]\n> Expires %s (%s after this request). After that, approvals don't count and the workflow fails.", formatTime(a.deadline), minutes(a.timeout))
	}

	var err error
	fmt.Printf(
		"Creating issue in repo %s/%s with the following content:\nTitle: %s\nApprovers: %s\nBody:\n%s\n",
		a.targetRepoOwner,
		a.targetRepoName,
		issueTitle,
		a.issueApprovers,
		issueBody,
	)
	// Use NewRequest+Do with a minimal response struct rather than client.Issues.Create.
	// Forgejo's issue response includes "repository.owner" as a plain string, but
	// go-github's Repository.Owner is a *User struct, causing an unmarshal error.
	// Our minimal struct omits Repository entirely, so the field is ignored.
	type createIssueResponse struct {
		Number    int    `json:"number"`
		HTMLURL   string `json:"html_url"`
		CreatedAt string `json:"created_at"`
	}
	req, err := a.client.NewRequest(ctx, "POST",
		fmt.Sprintf("repos/%s/%s/issues", a.targetRepoOwner, a.targetRepoName),
		&github.CreateIssueRequest{
			Title:     issueTitle,
			Body:      &issueBody,
			Assignees: a.issueApprovers,
			Labels:    a.issueLabels,
		},
	)
	if err != nil {
		return err
	}
	var created createIssueResponse
	if _, err = a.client.Do(req, &created); err != nil {
		return err
	}
	a.approvalIssueNumber = created.Number
	a.approvalIssue = &github.Issue{
		Number:  &created.Number,
		HTMLURL: &created.HTMLURL,
	}
	if a.timeout > 0 {
		a.cutoff = a.deadline
		if createdAt, err := time.Parse(time.RFC3339, created.CreatedAt); err == nil {
			a.cutoff = createdAt.Add(a.timeout)
		}
		fmt.Printf("Approval times out at %s; comments after %s (GitHub time) don't count\n", formatTime(a.deadline), formatTime(a.cutoff))
	} else {
		fmt.Println("No timeout-minutes set; waiting until the job is cancelled or times out.")
	}

	bodyChunks := splitLongString(a.issueBody)
	a.issueBodyCommentIDs = make(map[int64]struct{}, len(bodyChunks))
	for _, chunk := range bodyChunks {
		comment, _, err := a.client.Issues.CreateComment(ctx, a.targetRepoOwner, a.targetRepoName, created.Number, github.IssueCommentRequest{Body: chunk})
		if err != nil {
			return fmt.Errorf("failed to add comment chunk to issue: %w", err)
		}
		if comment.GetID() == 0 {
			return fmt.Errorf("issue body comment was created without an ID")
		}
		a.issueBodyCommentIDs[comment.GetID()] = struct{}{}
	}

	fmt.Printf("Issue created: %s\n", a.approvalIssue.GetHTMLURL())
	return nil
}

// listIssueComments sends If-None-Match when the last poll fit on one page:
// a 304 doesn't count against the rate limit. With 100 or more comments the
// first page can stay unchanged while a later one changes, so no ETag is kept.
func (a *approvalEnvironment) listIssueComments(ctx context.Context) ([]*github.IssueComment, error) {
	var comments []*github.IssueComment
	for page := 1; ; {
		req, err := a.client.NewRequest(ctx, "GET", fmt.Sprintf("repos/%s/%s/issues/%d/comments?per_page=100&page=%d", a.targetRepoOwner, a.targetRepoName, a.approvalIssueNumber, page), nil)
		if err != nil {
			return nil, err
		}
		if page == 1 && a.commentsETag != "" {
			req.Header.Set("If-None-Match", a.commentsETag)
		}
		var pageComments []*github.IssueComment
		resp, err := a.client.Do(req, &pageComments)
		if resp != nil {
			a.lastRate = resp.Rate
		}
		if e, ok := errors.AsType[*github.ErrorResponse](err); ok && page == 1 && e.Response != nil && e.Response.StatusCode == http.StatusNotModified {
			return a.cachedComments, nil
		}
		if err != nil {
			return nil, err
		}
		comments = append(comments, pageComments...)
		if resp.NextPage != 0 {
			page = resp.NextPage
			continue
		}
		a.commentsETag, a.cachedComments = "", nil
		if page == 1 && len(pageComments) < 100 {
			a.commentsETag, a.cachedComments = resp.Header.Get("ETag"), comments
		}
		return comments, nil
	}
}

// issueState decodes only the state; see patchIssueState for why not Issues.Get.
func (a *approvalEnvironment) issueState(ctx context.Context) (string, error) {
	req, err := a.client.NewRequest(ctx, "GET", fmt.Sprintf("repos/%s/%s/issues/%d", a.targetRepoOwner, a.targetRepoName, a.approvalIssueNumber), nil)
	if err != nil {
		return "", err
	}
	var issue struct {
		State string `json:"state"`
	}
	_, err = a.client.Do(req, &issue)
	return issue.State, err
}

func (a *approvalEnvironment) requiredApprovals() int {
	if a.minimumApprovals == 0 {
		return len(a.issueApprovers)
	}
	return a.minimumApprovals
}

func (a *approvalEnvironment) SetActionOutputs(outputs map[string]string) (bool, error) {
	outputFile := os.Getenv("GITHUB_OUTPUT")
	if outputFile == "" {
		return false, nil
	}

	f, err := os.OpenFile(outputFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return false, err
	}

	defer func() {
		_ = f.Close() // Error explicitly ignored as there is nothing to handle if file close fails.
	}()

	var pairs []string

	for key, value := range outputs {
		if !strings.Contains(value, "\n") {
			pairs = append(pairs, fmt.Sprintf("%s=%s", key, value))
			continue
		}
		delimiter := rand.Text()
		for strings.Contains(value, delimiter) {
			delimiter = rand.Text()
		}
		pairs = append(pairs, fmt.Sprintf("%s<<%s\n%s\n%s", key, delimiter, value, delimiter))
	}

	// Add a newline before writing the new outputs if the file is not empty. This prevents
	// two outputs from being written on the same line.
	fileInfo, err := f.Stat()
	if err != nil {
		return false, err
	}
	if fileInfo.Size() > 0 {
		if _, err := f.WriteString("\n"); err != nil {
			return false, err
		}
	}

	if _, err := f.WriteString(strings.Join(pairs, "\n")); err != nil {
		return false, err
	}

	return true, nil
}

// approval is an approver's comment that counted toward the minimum.
type approval struct {
	approver string // as listed in the approvers, so it passed the startup check
	comment  *github.IssueComment
}

type tally struct {
	status    approvalStatus
	approvals []approval           // in comment order; the last one met the minimum when Approved
	denial    *github.IssueComment // set when Denied
}

func (t tally) approvers() []string {
	names := make([]string, 0, len(t.approvals))
	for _, a := range t.approvals {
		names = append(names, a.approver)
	}
	return names
}

func approvalFromComments(comments []*github.IssueComment, approvers []string, minimumApprovals int, allowCommentReasons bool, issueBodyCommentIDs map[int64]struct{}) (tally, error) {
	remainingApprovers := make([]string, len(approvers))
	copy(remainingApprovers, approvers)

	if minimumApprovals == 0 {
		minimumApprovals = len(approvers)
	}

	var t tally
	for _, comment := range comments {
		if _, isIssueBodyComment := issueBodyCommentIDs[comment.GetID()]; isIssueBodyComment {
			continue
		}
		commentUser := comment.User.GetLogin()
		approverIdx := approversIndex(remainingApprovers, commentUser)
		if approverIdx < 0 {
			continue
		}

		commentBody := decisionText(comment.GetBody(), allowCommentReasons)
		isApprovalComment, err := isApproved(commentBody)
		if err != nil {
			return tally{}, err
		}
		if isApprovalComment {
			t.approvals = append(t.approvals, approval{approver: remainingApprovers[approverIdx], comment: comment})
			if len(remainingApprovers) == len(approvers)-minimumApprovals+1 {
				t.status = approvalStatusApproved
				return t, nil
			}
			remainingApprovers[approverIdx] = remainingApprovers[len(remainingApprovers)-1]
			remainingApprovers = remainingApprovers[:len(remainingApprovers)-1]
			continue
		}

		isDenialComment, err := isDenied(commentBody)
		if err != nil {
			return tally{}, err
		}
		if isDenialComment {
			t.status, t.denial = approvalStatusDenied, comment
			return t, nil
		}
	}

	t.status = approvalStatusPending
	return t, nil
}

// decisionText keeps the existing exact-comment behavior unless the optional
// comment-reason mode is enabled. In that mode only the first line determines
// the decision, so later lines can explain it without introducing ambiguous
// approval or denial keywords.
func decisionText(commentBody string, allowCommentReasons bool) string {
	if !allowCommentReasons {
		return commentBody
	}

	normalized := strings.ReplaceAll(commentBody, "\r\n", "\n")
	firstLine, _, _ := strings.Cut(normalized, "\n")
	return firstLine
}

func approversIndex(approvers []string, name string) int {
	for idx, approver := range approvers {
		if strings.EqualFold(approver, name) {
			return idx
		}
	}
	return -1
}

func isApproved(commentBody string) (bool, error) {
	for _, approvedWord := range approvedWords {
		re, err := regexp.Compile(fmt.Sprintf("(?i)^%s[.!]*\n*\\s*$", regexp.QuoteMeta(approvedWord)))
		if err != nil {
			fmt.Printf("Error parsing. %v", err)
			return false, err
		}

		matched := re.MatchString(commentBody)

		if matched {
			return true, nil
		}
	}

	return false, nil
}

func isDenied(commentBody string) (bool, error) {
	for _, deniedWord := range deniedWords {
		re, err := regexp.Compile(fmt.Sprintf("(?i)^%s[.!]*\n*\\s*$", regexp.QuoteMeta(deniedWord)))
		if err != nil {
			fmt.Printf("Error parsing. %v", err)
			return false, err
		}
		matched := re.MatchString(commentBody)
		if matched {
			return true, nil
		}
	}

	return false, nil
}

func formatAcceptedWords(words []string) string {
	var quotedWords []string

	for _, word := range words {
		quotedWords = append(quotedWords, fmt.Sprintf("\"%s\"", word))
	}

	return strings.Join(quotedWords, ", ")
}

func splitLongLine(line string, maxL int) ([]string, bool) {
	if len(line) <= maxL {
		return []string{line}, false
	}

	words := strings.Fields(line)
	var result []string
	var currentLine string

	for _, word := range words {
		if len(currentLine)+len(word)+1 > maxL {
			result = append(result, currentLine)
			currentLine = word
		} else {
			if currentLine != "" {
				currentLine += " "
			}
			currentLine += word
		}
	}
	if currentLine != "" {
		result = append(result, currentLine)
	}
	return result, true
}

func splitLongString(input string) []string {
	maxLength := 65536
	var result []string

	lines := strings.Split(input, "\n")
	currentChunk := strings.Builder{}
	currentLength := 0

	for i, line := range lines {
		lineLength := len(line)
		if i < len(lines)-1 {
			lineLength++
		}

		if currentLength+lineLength > maxLength {
			if currentChunk.Len() > 0 {
				result = append(result, currentChunk.String())
				currentChunk.Reset()
				currentLength = 0
			}
		}

		lineSplit, isLongLine := splitLongLine(line, maxLength)
		if isLongLine {
			if currentChunk.Len() > 0 {
				result = append(result, currentChunk.String())
				currentChunk.Reset()
			}
			result = append(result, lineSplit[:len(lineSplit)-1]...)
			currentChunk.WriteString(lineSplit[len(lineSplit)-1])
			currentLength = len(lineSplit[len(lineSplit)-1])
		} else {
			currentChunk.WriteString(line)
			currentLength += lineLength
		}

		if i < len(lines)-1 {
			currentChunk.WriteString("\n")
		}
	}
	if currentChunk.Len() > 0 {
		result = append(result, currentChunk.String())
	}
	return result
}

func minutes(d time.Duration) string {
	if n := int(d / time.Minute); n != 1 {
		return fmt.Sprintf("%d minutes", n)
	}
	return "1 minute"
}
