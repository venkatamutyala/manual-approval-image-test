package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	defaultPollingInterval time.Duration = 10 * time.Second

	envVarRepoFullName                       string = "GITHUB_REPOSITORY"
	envVarRunID                              string = "GITHUB_RUN_ID"
	envVarRepoOwner                          string = "GITHUB_REPOSITORY_OWNER"
	envVarWorkflowInitiator                  string = "GITHUB_ACTOR"
	envVarToken                              string = "INPUT_SECRET"
	envVarApprovers                          string = "INPUT_APPROVERS"
	envVarMinimumApprovals                   string = "INPUT_MINIMUM-APPROVALS"
	envVarIssueTitle                         string = "INPUT_ISSUE-TITLE"
	envVarIssueBody                          string = "INPUT_ISSUE-BODY"
	envVarIssueLabels                        string = "INPUT_ISSUE-LABELS"
	envVarIssueBodyFilePath                  string = "INPUT_ISSUE-BODY-FILE-PATH"
	envVarExcludeWorkflowInitiatorAsApprover string = "INPUT_EXCLUDE-WORKFLOW-INITIATOR-AS-APPROVER"
	envVarAdditionalApprovedWords            string = "INPUT_ADDITIONAL-APPROVED-WORDS"
	envVarAdditionalDeniedWords              string = "INPUT_ADDITIONAL-DENIED-WORDS"
	envVarFailOnDenial                       string = "INPUT_FAIL-ON-DENIAL"
	envVarTargetRepoOwner                    string = "INPUT_TARGET-REPOSITORY-OWNER"
	envVarTargetRepo                         string = "INPUT_TARGET-REPOSITORY"
	envVarPollingIntervalSeconds             string = "INPUT_POLLING-INTERVAL-SECONDS"
	envVarCloseIssueMeansDenial              string = "INPUT_CLOSE-ISSUE-MEANS-DENIAL"
	envVarAllowCommentReasons                string = "INPUT_ALLOW-COMMENT-REASONS"
	envVarTimeoutMinutes                     string = "INPUT_TIMEOUT-MINUTES"
)

// Built-in words; loadEnvironment appends the additional-*-words inputs.
var (
	approvedWords = []string{"approved", "approve", "lgtm", "yes"}
	deniedWords   = []string{"denied", "deny", "no"}
)

// readList splits a comma-separated input, dropping empty entries.
func readList(envVar string) []string {
	words := []string{}
	for word := range strings.SplitSeq(os.Getenv(envVar), ",") {
		if word = strings.TrimSpace(word); word != "" {
			words = append(words, word)
		}
	}
	return words
}

// trimWord drops the trailing "." and "!" that the match pattern allows anyway.
func trimWord(word string) string {
	return strings.TrimRight(word, ".!")
}

// checkWords rejects words that can't match as written, and any word that is
// both an approve and a deny word: approval is checked first, so it would win.
// EqualFold folds case the same way the matcher's (?i) does.
func checkWords(approved, denied []string) error {
	var errs []error
	for _, word := range slices.Concat(approved, denied) {
		switch {
		case strings.ContainsAny(word, "\r\n"):
			errs = append(errs, fmt.Errorf("word %q contains a line break; words must be on one line", word))
		case trimWord(word) == "":
			errs = append(errs, fmt.Errorf("word %q is only punctuation, so a bare \".\" or \"!\" comment would match it; remove it", word))
		}
	}
	for _, a := range approved {
		for _, d := range denied {
			if strings.EqualFold(trimWord(a), trimWord(d)) {
				errs = append(errs, fmt.Errorf("%q is an approve word and %q is a deny word, and a comment matches both; remove one", a, d))
			}
		}
	}
	return errors.Join(errs...)
}
