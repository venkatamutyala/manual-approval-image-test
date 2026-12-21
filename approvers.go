package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/go-github/v93/github"
)

// GitHub usernames, app bots ("name[bot]") and team slugs; periods are allowed
// because team names are converted to slugs below.
var approverEntryPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(\[bot\])?$`)

// checkApproverEntries rejects entries that can't be a username or team slug,
// such as names separated by spaces or newlines instead of commas.
func checkApproverEntries(entries []string) []error {
	if len(entries) == 0 {
		return []error{fmt.Errorf("input approvers has no names; list usernames or team slugs, separated by commas")}
	}
	var errs []error
	for _, entry := range entries {
		if !approverEntryPattern.MatchString(entry) {
			errs = append(errs, fmt.Errorf("approver %q isn't a GitHub username or team slug; use bare names without @, spaces or org/, separated by commas", entry))
		}
	}
	return errs
}

// retrieveApprovers expands teams and, if asked, drops the workflow initiator.
// An entry that isn't a team the token can read is kept only if that user can
// be assigned issues in the issue's repository: otherwise whoever owns a
// matching login could approve. excluded reports whether the initiator was
// dropped.
func retrieveApprovers(ctx context.Context, client *github.Client, org, targetOwner, targetRepo string, entries []string, initiator string, excludeInitiator bool) (approvers []string, excluded bool, err error) {
	var errs []error
	var assignable map[string]bool
	for _, entry := range entries {
		users := expandGroupFromUser(ctx, client, org, entry)
		if users == nil {
			// App bots skip the check: an App can only comment where it's installed.
			if !strings.HasSuffix(entry, "[bot]") {
				if assignable == nil {
					if assignable, err = listAssignable(ctx, client, targetOwner, targetRepo); err != nil {
						return nil, false, fmt.Errorf("couldn't list who can be assigned issues in %s/%s: %s", targetOwner, targetRepo, describeAPIError(err))
					}
				}
				if !assignable[strings.ToLower(entry)] {
					errs = append(errs, fmt.Errorf("approver %q isn't a team in %s that the token can read, nor a user who can be assigned issues in %s/%s; for a team, give the token organization Members: read", entry, org, targetOwner, targetRepo))
					continue
				}
			}
			users = []string{entry}
		}
		for _, user := range users {
			if excludeInitiator && strings.EqualFold(user, initiator) {
				fmt.Printf("Not adding %s as an approver: they started this workflow\n", user)
				excluded = true
				continue
			}
			approvers = append(approvers, user)
		}
	}
	return deduplicateUsers(approvers), excluded, errors.Join(errs...)
}

// listAssignable returns the lowercased logins that can be assigned issues in
// the repository. GitHub and Forgejo both count owners and team access here;
// Forgejo's collaborator check doesn't.
func listAssignable(ctx context.Context, client *github.Client, owner, repo string) (map[string]bool, error) {
	logins := map[string]bool{}
	opts := &github.ListOptions{PerPage: 100}
	for {
		users, resp, err := client.Issues.ListAssignees(ctx, owner, repo, opts)
		if err != nil {
			return nil, err
		}
		for _, u := range users {
			logins[strings.ToLower(u.GetLogin())] = true
		}
		if resp.NextPage == 0 {
			return logins, nil
		}
		opts.Page = resp.NextPage
	}
}

// expandGroupFromUser returns the team's members, or nil if userOrTeam isn't a team.
func expandGroupFromUser(ctx context.Context, client *github.Client, org, userOrTeam string) []string {
	fmt.Printf("Attempting to expand user %s/%s as a group (may not succeed)\n", org, userOrTeam)

	// GitHub replaces periods in the team name with hyphens. If a period is
	// passed to the request it would result in a 404. So we need to replace
	// and occurrences with a hyphen.
	formattedUserOrTeam := strings.ReplaceAll(userOrTeam, ".", "-")

	users, _, err := client.Teams.ListTeamMembersBySlug(ctx, org, formattedUserOrTeam, &github.TeamListTeamMembersOptions{})
	if err != nil {
		fmt.Printf("%v\n", err)
		return nil
	}

	userNames := make([]string, 0, len(users))
	for _, user := range users {
		userNames = append(userNames, user.GetLogin())
	}
	return userNames
}

// GitHub logins are case-insensitive; keep the first spelling of each.
func deduplicateUsers(users []string) []string {
	seen := make(map[string]bool)
	uniqUsers := []string{}
	for _, user := range users {
		key := strings.ToLower(user)
		if !seen[key] {
			seen[key] = true
			uniqUsers = append(uniqUsers, user)
		}
	}
	return uniqUsers
}
