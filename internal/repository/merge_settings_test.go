package repository

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
)

// mergeSettingsCmd is the gh command that reads the merge settings of
// owner/name, spelled out so that a change to the query fails the tests that
// mock it.
func mergeSettingsCmd(owner, name string) string {
	return "api graphql -f query=query($owner:String!,$name:String!){repository(owner:$owner,name:$name){autoMergeAllowed allowUpdateBranch squashMergeCommitTitle squashMergeCommitMessage mergeCommitTitle mergeCommitMessage}} -f owner=" + owner + " -f name=" + name + " --jq .data.repository"
}

// pullRequestSettingsCmd is the gh command that reads the pull request
// feature and its creation policy of owner/name.
func pullRequestSettingsCmd(owner, name string) string {
	return "api repos/" + owner + "/" + name + " --jq {has_pull_requests,pull_request_creation_policy}"
}

// mergeSettingsJSON is what the merge settings query answers for a repository
// with GitHub's defaults.
const mergeSettingsJSON = `{"autoMergeAllowed":false,"allowUpdateBranch":false,"squashMergeCommitTitle":"COMMIT_OR_PR_TITLE","squashMergeCommitMessage":"COMMIT_MESSAGES","mergeCommitTitle":"MERGE_MESSAGE","mergeCommitMessage":"PR_TITLE"}`

func TestMergeSettingsArgs(t *testing.T) {
	if got, want := strings.Join(mergeSettingsArgs("myorg", "myrepo"), " "), mergeSettingsCmd("myorg", "myrepo"); got != want {
		t.Errorf("command:\n got %s\nwant %s", got, want)
	}
}

func TestFetchMergeSettings(t *testing.T) {
	cmd := mergeSettingsCmd("myorg", "myrepo")
	// What gh leaves in the error when GitHub answers a GraphQL query with
	// errors: the response on stdout, the first message on stderr.
	answered := func(stdout, stderr string) error {
		return &gh.ExitError{ExitCode: 1, Stdout: stdout, Stderr: stderr}
	}

	tests := []struct {
		name string
		out  string
		err  error
		want mergeSettings
		// unreadable: the error is errMergeSettingsUnreadable and names these.
		unreadable []string
		wantErr    bool
	}{
		{
			name: "every setting as GitHub has it",
			out:  `{"autoMergeAllowed":true,"allowUpdateBranch":false,"squashMergeCommitTitle":"PR_TITLE","squashMergeCommitMessage":"BLANK","mergeCommitTitle":"MERGE_MESSAGE","mergeCommitMessage":"PR_BODY"}`,
			want: mergeSettings{
				AllowAutoMerge: true, AllowUpdateBranch: false,
				SquashMergeCommitTitle: "PR_TITLE", SquashMergeCommitMessage: "BLANK",
				MergeCommitTitle: "MERGE_MESSAGE", MergeCommitMessage: "PR_BODY",
			},
		},
		{
			// Never read as false: a manifest that sets it to true would plan
			// a change that is not one, and one that sets false none.
			name:       "a flag that is null",
			out:        `{"autoMergeAllowed":true,"allowUpdateBranch":null,"squashMergeCommitTitle":"PR_TITLE","squashMergeCommitMessage":"BLANK","mergeCommitTitle":"MERGE_MESSAGE","mergeCommitMessage":"PR_BODY"}`,
			unreadable: []string{"allow_update_branch"},
		},
		{
			name:       "a flag that is left out",
			out:        `{"allowUpdateBranch":true,"squashMergeCommitTitle":"PR_TITLE","squashMergeCommitMessage":"BLANK","mergeCommitTitle":"MERGE_MESSAGE","mergeCommitMessage":"PR_BODY"}`,
			unreadable: []string{"allow_auto_merge"},
		},
		{
			// Never read as GitHub's default.
			name:       "titles and messages that are null",
			out:        `{"autoMergeAllowed":true,"allowUpdateBranch":true,"squashMergeCommitTitle":null,"squashMergeCommitMessage":null,"mergeCommitTitle":null,"mergeCommitMessage":null}`,
			unreadable: []string{"squash_merge_commit_title", "squash_merge_commit_message", "merge_commit_title", "merge_commit_message"},
		},
		{
			name:       "no repository in the answer",
			out:        `null`,
			unreadable: []string{"allow_auto_merge", "allow_update_branch", "squash_merge_commit_title", "squash_merge_commit_message", "merge_commit_title", "merge_commit_message"},
		},
		{
			name: "a field the server does not have",
			err: answered(`{"errors":[{"path":["query","repository","allowUpdateBranch"],"extensions":{"code":"undefinedField"},"message":"Field 'allowUpdateBranch' doesn't exist on type 'Repository'"}]}`,
				"gh: Field 'allowUpdateBranch' doesn't exist on type 'Repository'"),
			unreadable: []string{"Field 'allowUpdateBranch' doesn't exist on type 'Repository'"},
		},
		{
			name:    "a rate limit is not an answer about the settings",
			err:     answered(`{"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`, "gh: API rate limit exceeded"),
			wantErr: true,
		},
		{
			name:    "a request that got no answer",
			err:     &gh.ExitError{ExitCode: 1, Stderr: "dial tcp: i/o timeout"},
			wantErr: true,
		},
		{
			name:    "a response that does not parse",
			out:     `not json`,
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &gh.MockRunner{Strict: true, Responses: map[string][]byte{}, Errors: map[string]error{}}
			if tt.err != nil {
				mock.Errors[cmd] = tt.err
			} else {
				mock.Responses[cmd] = []byte(tt.out)
			}
			got, err := NewProcessor(mock, nil).fetchMergeSettings(context.Background(), "myorg", "myrepo")
			switch {
			case tt.unreadable != nil:
				if !errors.Is(err, errMergeSettingsUnreadable) {
					t.Fatalf("err = %v, want errMergeSettingsUnreadable", err)
				}
				for _, s := range tt.unreadable {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("error %q does not name %q", err, s)
					}
				}
			case tt.wantErr:
				if err == nil || errors.Is(err, errMergeSettingsUnreadable) {
					t.Fatalf("err = %v, want an error that is not errMergeSettingsUnreadable", err)
				}
			default:
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if got != tt.want {
					t.Errorf("got %+v, want %+v", got, tt.want)
				}
			}
		})
	}
}

func TestFetchPullRequestSettings(t *testing.T) {
	cmd := pullRequestSettingsCmd("myorg", "myrepo")
	tests := []struct {
		name string
		out  string
		want pullRequestSettings
	}{
		{"as GitHub has them", `{"has_pull_requests":false,"pull_request_creation_policy":"collaborators_only"}`,
			pullRequestSettings{HasPullRequests: false, PullRequestCreation: manifest.PullRequestCreationCollaboratorsOnly}},
		// A server without the feature: pull requests are on, for everyone.
		{"left out", `{"has_pull_requests":null,"pull_request_creation_policy":null}`,
			pullRequestSettings{HasPullRequests: true, PullRequestCreation: manifest.PullRequestCreationAll}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &gh.MockRunner{Strict: true, Responses: map[string][]byte{cmd: []byte(tt.out)}}
			got, err := NewProcessor(mock, nil).fetchPullRequestSettings(context.Background(), "myorg", "myrepo")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}
