package fileset

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/manifest"
	"github.com/babarot/gh-infra/internal/ui"
)

func init() {
	ui.DisableStyles()
}

// helper: build a GitHub Contents API JSON response
func contentsJSON(content, sha string) []byte {
	encoded := base64.StdEncoding.EncodeToString([]byte(content))
	resp := struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
		SHA      string `json:"sha"`
	}{
		Content:  encoded,
		Encoding: "base64",
		SHA:      sha,
	}
	b, _ := json.Marshal(resp)
	return b
}

// helper: build a mock key for the contents API fetch call
func contentsKey(repo, path string) string {
	return fmt.Sprintf("api repos/%s/contents/%s", repo, path)
}

func makeFileSet(owner, repo string, files []manifest.FileEntry) []*manifest.FileSet {
	return []*manifest.FileSet{
		{
			Metadata: manifest.FileSetMetadata{Owner: owner},
			Spec: manifest.FileSetSpec{
				Repositories: []manifest.FileSetRepository{{Name: repo}},
				Files:        files,
			},
		},
	}
}

// ---------------------------------------------------------------------------
// Plan tests
// ---------------------------------------------------------------------------

func TestPlan_NewFile(t *testing.T) {
	mock := &gh.MockRunner{
		Responses: map[string][]byte{},
		Errors: map[string]error{
			contentsKey("owner/repo", ".github/ci.yml"): gh.ErrNotFound,
		},
	}
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
	fileSets := makeFileSet("owner", "repo", []manifest.FileEntry{
		{Path: ".github/ci.yml", Content: "name: CI"},
	})

	changes, _ := p.Plan(context.Background(), fileSets, "", nil)

	if len(changes) != 1 {
		t.Fatalf("expected 1 change, got %d", len(changes))
	}
	if changes[0].Type != ChangeCreate {
		t.Errorf("expected ChangeCreate, got %s", changes[0].Type)
	}
	if changes[0].Desired != "name: CI" {
		t.Errorf("unexpected desired content: %q", changes[0].Desired)
	}
}

func TestPlan_NoChange(t *testing.T) {
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			contentsKey("owner/repo", ".github/ci.yml"): contentsJSON("name: CI", "abc123"),
		},
		Errors: map[string]error{},
	}
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
	fileSets := makeFileSet("owner", "repo", []manifest.FileEntry{
		{Path: ".github/ci.yml", Content: "name: CI"},
	})

	changes, _ := p.Plan(context.Background(), fileSets, "", nil)

	if len(changes) != 1 {
		t.Fatalf("expected 1 change, got %d", len(changes))
	}
	if changes[0].Type != ChangeNoOp {
		t.Errorf("expected ChangeNoOp, got %s", changes[0].Type)
	}
}

func TestPlan_ContentDiffers(t *testing.T) {
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			contentsKey("owner/repo", ".github/ci.yml"): contentsJSON("old content", "sha1"),
		},
		Errors: map[string]error{},
	}
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
	fileSets := makeFileSet("owner", "repo", []manifest.FileEntry{
		{Path: ".github/ci.yml", Content: "new content"},
	})

	changes, _ := p.Plan(context.Background(), fileSets, "", nil)

	if len(changes) != 1 {
		t.Fatalf("expected 1 change, got %d", len(changes))
	}
	c := changes[0]
	if c.Type != ChangeUpdate {
		t.Errorf("expected ChangeUpdate, got %s", c.Type)
	}
	if c.SHA != "sha1" {
		t.Errorf("expected SHA=sha1, got %s", c.SHA)
	}
}

func TestPlan_CreateOnly_FileNotExists(t *testing.T) {
	mock := &gh.MockRunner{
		Responses: map[string][]byte{},
		Errors: map[string]error{
			contentsKey("owner/repo", "VERSION"): gh.ErrNotFound,
		},
	}
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
	fileSets := makeFileSet("owner", "repo", []manifest.FileEntry{
		{Path: "VERSION", Content: "0.1.0", Reconcile: manifest.ReconcileCreateOnly},
	})

	changes, _ := p.Plan(context.Background(), fileSets, "", nil)

	if len(changes) != 1 {
		t.Fatalf("expected 1 change, got %d", len(changes))
	}
	if changes[0].Type != ChangeCreate {
		t.Errorf("expected ChangeCreate, got %s", changes[0].Type)
	}
}

func TestPlan_CreateOnly_FileExists(t *testing.T) {
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			contentsKey("owner/repo", "VERSION"): contentsJSON("0.2.0", "sha1"),
		},
		Errors: map[string]error{},
	}
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
	fileSets := makeFileSet("owner", "repo", []manifest.FileEntry{
		{Path: "VERSION", Content: "0.1.0", Reconcile: manifest.ReconcileCreateOnly},
	})

	changes, _ := p.Plan(context.Background(), fileSets, "", nil)

	if len(changes) != 1 {
		t.Fatalf("expected 1 change, got %d", len(changes))
	}
	if changes[0].Type != ChangeNoOp {
		t.Errorf("expected ChangeNoOp (file exists, create_only ignores), got %s", changes[0].Type)
	}
}

func TestPlan_MultipleFilesDiffer(t *testing.T) {
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			contentsKey("owner/repo", "a.txt"): contentsJSON("old a", "sha-a"),
			contentsKey("owner/repo", "b.txt"): contentsJSON("old b", "sha-b"),
		},
		Errors: map[string]error{},
	}
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))

	fileSets := makeFileSet("owner", "repo", []manifest.FileEntry{
		{Path: "a.txt", Content: "new a"},
		{Path: "b.txt", Content: "new b"},
	})

	changes, err := p.Plan(context.Background(), fileSets, "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(changes) != 2 {
		t.Fatalf("expected 2 changes, got %d", len(changes))
	}

	// Both files differ → ChangeUpdate
	if changes[0].Type != ChangeUpdate {
		t.Errorf("a.txt: expected ChangeUpdate, got %s", changes[0].Type)
	}
	if changes[1].Type != ChangeUpdate {
		t.Errorf("b.txt: expected ChangeUpdate, got %s", changes[1].Type)
	}
}

func TestPlan_SameIdentityFileSetsKeepOrigin(t *testing.T) {
	// hooks/stale is in the repo but not in the authoritative hooks FileSet,
	// so it is planned as an orphan delete.
	hookDir := []struct{ Path, Type string }{
		{Path: "hooks/pre-commit", Type: "file"},
		{Path: "hooks/stale", Type: "file"},
	}
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			contentsKey("owner/repo", "ci.yml"):           contentsJSON("ci", "sha-ci"),
			contentsKey("owner/repo", "hooks/pre-commit"): contentsJSON("old hook", "sha-hook"),
			contentsKey("owner/repo", "hooks"):            dirContentsJSON(hookDir),
		},
		Errors: map[string]error{},
	}
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))

	// Both FileSets are unnamed and target the same repo, so they share an Identity.
	ciFS := makeFileSet("owner", "repo", []manifest.FileEntry{{Path: "ci.yml", Content: "ci"}})[0]
	hookFS := makeFileSet("owner", "repo", []manifest.FileEntry{{
		Path:      "hooks/pre-commit",
		Content:   "new hook",
		Reconcile: manifest.ReconcileAuthoritative,
		DirScope:  "hooks",
	}})[0]

	changes, err := p.Plan(context.Background(), []*manifest.FileSet{ciFS, hookFS}, "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := map[string]struct {
		fileSet    *manifest.FileSet
		changeType ChangeType
	}{
		"ci.yml":           {ciFS, ChangeNoOp},
		"hooks/pre-commit": {hookFS, ChangeUpdate},
		"hooks/stale":      {hookFS, ChangeDelete},
	}
	if len(changes) != len(want) {
		t.Fatalf("expected %d changes, got %d: %+v", len(want), len(changes), changes)
	}
	for _, c := range changes {
		w, ok := want[c.Path]
		if !ok {
			t.Errorf("unexpected change for %s", c.Path)
			continue
		}
		if c.Type != w.changeType {
			t.Errorf("%s: type = %s, want %s", c.Path, c.Type, w.changeType)
		}
		if c.FileSet != w.fileSet {
			t.Errorf("%s: planned by the wrong FileSet", c.Path)
		}
	}
}

// ---------------------------------------------------------------------------
// Apply tests
// ---------------------------------------------------------------------------

// WildcardMockRunner extends MockRunner to return a default response for unmatched keys.
type WildcardMockRunner struct {
	gh.MockRunner
	DefaultResponse []byte
}

func (m *WildcardMockRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	key := strings.Join(args, " ")
	m.Called = append(m.Called, args)
	if err, ok := m.Errors[key]; ok {
		return nil, err
	}
	if resp, ok := m.Responses[key]; ok {
		return resp, nil
	}
	// Return default response for unmatched calls (Git Data API calls with dynamic args)
	return m.DefaultResponse, nil
}

func (m *WildcardMockRunner) RunOnce(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return m.Run(ctx, args...)
}

// setupGraphQLMock creates a WildcardMockRunner for the GraphQL-based commit path.
func setupGraphQLMock(repo string) *WildcardMockRunner {
	mock := &WildcardMockRunner{
		MockRunner: gh.MockRunner{
			Responses: map[string][]byte{
				// Get default branch
				fmt.Sprintf("repo view %s --json defaultBranchRef --jq .defaultBranchRef.name", repo): []byte("main"),
				// Get HEAD SHA
				fmt.Sprintf("api repos/%s/git/ref/heads/main --jq .object.sha", repo): []byte("head123"),
			},
			Errors: map[string]error{},
		},
		// Default response for GraphQL mutation and other dynamic calls
		DefaultResponse: []byte(`{"data":{"createCommitOnBranch":{"commit":{"oid":"new-sha-456"}}}}`),
	}
	return mock
}

func TestApply_CreateFile(t *testing.T) {
	mock := setupGraphQLMock("owner/repo")
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))

	changes := []Change{
		{
			FileSetID: "ci-files",
			Target:    "owner/repo",
			Path:      ".github/ci.yml",
			Type:      ChangeCreate,
			Desired:   "name: CI",
		},
	}

	results := p.Apply(context.Background(), changes, ApplyOptions{FileSetID: "test"}, noopProgressReporter{})

	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Err != nil {
		t.Errorf("unexpected error: %v", results[0].Err)
	}

	// Verify GraphQL mutation was called
	callLog := strings.Join(flattenCalls(mock.Called), " | ")
	if !strings.Contains(callLog, "api graphql") {
		t.Errorf("expected GraphQL mutation call, got: %s", callLog)
	}
}

func TestApply_UpdateFile(t *testing.T) {
	mock := setupGraphQLMock("owner/repo")
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))

	changes := []Change{
		{
			FileSetID: "ci-files",
			Target:    "owner/repo",
			Path:      ".github/ci.yml",
			Type:      ChangeUpdate,
			Desired:   "name: CI v2",
			SHA:       "old123",
		},
	}

	results := p.Apply(context.Background(), changes, ApplyOptions{FileSetID: "test"}, noopProgressReporter{})

	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Err != nil {
		t.Errorf("unexpected error: %v", results[0].Err)
	}
}

func flattenCalls(calls [][]string) []string {
	var flat []string
	for _, call := range calls {
		flat = append(flat, strings.Join(call, " "))
	}
	return flat
}

func TestApply_NoOpNotApplied(t *testing.T) {
	mock := &gh.MockRunner{
		Responses: map[string][]byte{},
		Errors:    map[string]error{},
	}
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))

	changes := []Change{
		{Type: ChangeNoOp, Target: "owner/repo", Path: "a.txt"},
		{Type: ChangeNoOp, Target: "owner/repo", Path: "b.txt"},
	}

	results := p.Apply(context.Background(), changes, ApplyOptions{FileSetID: "test"}, noopProgressReporter{})

	if len(results) != 0 {
		t.Errorf("expected 0 results for noop, got %d", len(results))
	}
	if len(mock.Called) != 0 {
		t.Errorf("expected no runner calls, got %d", len(mock.Called))
	}
}

// ---------------------------------------------------------------------------
// HasChanges tests
// ---------------------------------------------------------------------------

func TestHasChanges_AllNoOp(t *testing.T) {
	changes := []Change{
		{Type: ChangeNoOp},
		{Type: ChangeNoOp},
		{Type: ChangeNoOp},
	}
	if HasChanges(changes) {
		t.Error("expected HasChanges=false for all noop")
	}
}

func TestHasChanges_WithCreateOrUpdate(t *testing.T) {
	tests := []struct {
		name    string
		changes []Change
		want    bool
	}{
		{
			name:    "with create",
			changes: []Change{{Type: ChangeNoOp}, {Type: ChangeCreate}},
			want:    true,
		},
		{
			name:    "with update",
			changes: []Change{{Type: ChangeUpdate}},
			want:    true,
		},
		{
			name:    "empty",
			changes: []Change{},
			want:    false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := HasChanges(tt.changes)
			if got != tt.want {
				t.Errorf("HasChanges() = %v, want %v", got, tt.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// CountChanges tests
// ---------------------------------------------------------------------------

func TestCountChanges(t *testing.T) {
	changes := []Change{
		{Type: ChangeCreate},
		{Type: ChangeCreate},
		{Type: ChangeUpdate},
		{Type: ChangeNoOp},
	}

	creates, updates, deletes := CountChanges(changes)

	if creates != 2 {
		t.Errorf("creates: got %d, want 2", creates)
	}
	if updates != 1 {
		t.Errorf("updates: got %d, want 1", updates)
	}
	if deletes != 0 {
		t.Errorf("deletes: got %d, want 0", deletes)
	}
}

// ---------------------------------------------------------------------------
// Authoritative mode tests
// ---------------------------------------------------------------------------

// dirContentsJSON builds a GitHub Contents API JSON response for a directory listing.
func dirContentsJSON(files []struct{ Path, Type string }) []byte {
	type item struct {
		Path string `json:"path"`
		Type string `json:"type"`
	}
	var items []item
	for _, f := range files {
		items = append(items, item{Path: f.Path, Type: f.Type})
	}
	b, _ := json.Marshal(items)
	return b
}

func TestPlan_MirrorDetectsOrphans(t *testing.T) {
	// file1.yml is declared in YAML, file2.yml is NOT → file2.yml should be ChangeDelete
	dirFiles := []struct{ Path, Type string }{
		{Path: "config/file1.yml", Type: "file"},
		{Path: "config/file2.yml", Type: "file"},
	}

	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			// file1.yml exists in repo with same content → NoOp
			contentsKey("owner/repo", "config/file1.yml"): contentsJSON("content1", "sha1"),
			// directory listing for authoritative orphan detection
			contentsKey("owner/repo", "config"): dirContentsJSON(dirFiles),
		},
		Errors: map[string]error{},
	}
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))

	fileSets := []*manifest.FileSet{
		{
			Metadata: manifest.FileSetMetadata{Owner: "owner"},
			Spec: manifest.FileSetSpec{
				Repositories: []manifest.FileSetRepository{{Name: "repo"}},
				Files: []manifest.FileEntry{
					{
						Path:      "config/file1.yml",
						Content:   "content1",
						Reconcile: manifest.ReconcileAuthoritative,
						DirScope:  "config",
					},
				},
			},
		},
	}

	changes, err := p.Plan(context.Background(), fileSets, "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Expect 2 changes: NoOp for file1.yml, Delete for file2.yml
	if len(changes) != 2 {
		t.Fatalf("expected 2 changes, got %d: %+v", len(changes), changes)
	}

	var foundDelete bool
	for _, c := range changes {
		if c.Path == "config/file2.yml" && c.Type == ChangeDelete {
			foundDelete = true
		}
	}
	if !foundDelete {
		t.Errorf("expected ChangeDelete for config/file2.yml, changes: %+v", changes)
	}
}

func TestPlan_AdditiveIgnoresOrphans(t *testing.T) {
	// Same setup but with additive mode — no deletes should be generated
	dirFiles := []struct{ Path, Type string }{
		{Path: "config/file1.yml", Type: "file"},
		{Path: "config/file2.yml", Type: "file"},
	}

	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			contentsKey("owner/repo", "config/file1.yml"): contentsJSON("content1", "sha1"),
			// directory listing should NOT be called for additive mode, but include it to be safe
			contentsKey("owner/repo", "config"): dirContentsJSON(dirFiles),
		},
		Errors: map[string]error{},
	}
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))

	fileSets := []*manifest.FileSet{
		{
			Metadata: manifest.FileSetMetadata{Owner: "owner"},
			Spec: manifest.FileSetSpec{
				Repositories: []manifest.FileSetRepository{{Name: "repo"}},
				Files: []manifest.FileEntry{
					{
						Path:      "config/file1.yml",
						Content:   "content1",
						Reconcile: manifest.ReconcileAdditive,
						DirScope:  "config",
					},
				},
			},
		},
	}

	changes, err := p.Plan(context.Background(), fileSets, "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for _, c := range changes {
		if c.Type == ChangeDelete {
			t.Errorf("additive mode should not generate ChangeDelete, got delete for %s", c.Path)
		}
	}
}

func TestCountChanges_WithDeletes(t *testing.T) {
	changes := []Change{
		{Type: ChangeCreate},
		{Type: ChangeUpdate},
		{Type: ChangeDelete},
		{Type: ChangeDelete},
		{Type: ChangeNoOp},
	}

	creates, updates, deletes := CountChanges(changes)

	if creates != 1 {
		t.Errorf("creates: got %d, want 1", creates)
	}
	if updates != 1 {
		t.Errorf("updates: got %d, want 1", updates)
	}
	if deletes != 2 {
		t.Errorf("deletes: got %d, want 2", deletes)
	}
}

func TestHasChanges_ChangeDelete(t *testing.T) {
	changes := []Change{
		{Type: ChangeNoOp},
		{Type: ChangeDelete},
	}
	if !HasChanges(changes) {
		t.Error("expected HasChanges=true when ChangeDelete is present")
	}
}

func TestHasChanges_OnlyDeletes(t *testing.T) {
	changes := []Change{
		{Type: ChangeDelete},
	}
	if !HasChanges(changes) {
		t.Error("expected HasChanges=true when only ChangeDelete changes exist")
	}
}

// ---------------------------------------------------------------------------
// isHeadConflict and retry tests
// ---------------------------------------------------------------------------

// headConflictMsg is the createCommitOnBranch error GitHub returns on a HEAD conflict.
const headConflictMsg = `Ref refs/heads/main is at 8a01e46eaafa9d5a42ce492811815793a1a8115c but expected 7aed98ecf7eb8a936681db1bdea96c31db64b8bb`

// legacyHeadConflictMsg is the wording createCommitOnBranch used for a HEAD conflict before headConflictMsg.
const legacyHeadConflictMsg = `Expected branch to point to "1d13718b1408525401981e76c82e25c8c1d6dc67" but it did not.  Pull and try again.`

func TestIsHeadConflict(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"real GitHub error wrapped by commitViaGraphQL", fmt.Errorf("graphql mutation: %w", errors.New(headConflictMsg)), true},
		{"real GitHub error from graphql errors payload", fmt.Errorf("graphql: %s", headConflictMsg), true},
		{"legacy GitHub error wrapped by commitViaGraphQL", fmt.Errorf("graphql mutation: %w", errors.New(legacyHeadConflictMsg)), true},
		{"legacy GitHub error from graphql errors payload", fmt.Errorf("graphql: %s", legacyHeadConflictMsg), true},
		{"partial match", errors.New("Ref refs/heads/main is at 8a01e46e"), false},
		{"partial match of legacy wording", errors.New("Expected branch to point to main"), false},
		{"unrelated graphql error", fmt.Errorf("graphql: some other error"), false},
		{"Git Data API non-fast-forward ref update", fmt.Errorf("update ref: %w", errors.New("gh: Update is not a fast forward (HTTP 422)")), true},
		{"nil", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isHeadConflict(tt.err); got != tt.want {
				t.Errorf("isHeadConflict(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// SequenceMockRunner returns different responses for successive calls matching a prefix.
type SequenceMockRunner struct {
	gh.MockRunner
	DefaultResponse []byte
	sequences       map[string][]sequenceEntry
	callCounts      map[string]int
	mu              sync.Mutex
}

type sequenceEntry struct {
	response []byte
	err      error
}

func (m *SequenceMockRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	key := strings.Join(args, " ")
	m.mu.Lock()
	m.Called = append(m.Called, args)
	m.CalledStdin = append(m.CalledStdin, nil)
	for prefix, entries := range m.sequences {
		if strings.HasPrefix(key, prefix) {
			idx := m.callCounts[prefix]
			m.callCounts[prefix]++
			m.mu.Unlock()
			if idx < len(entries) {
				e := entries[idx]
				return e.response, e.err
			}
			return m.DefaultResponse, nil
		}
	}
	m.mu.Unlock()
	if err, ok := m.Errors[key]; ok {
		return nil, err
	}
	if resp, ok := m.Responses[key]; ok {
		return resp, nil
	}
	return m.DefaultResponse, nil
}

func (m *SequenceMockRunner) RunOnce(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	return m.Run(ctx, args...)
}

// newHeadConflictMock returns a runner whose first createCommitOnBranch call fails with
// a HEAD conflict and whose second succeeds. extraSequences adds per-prefix responses.
func newHeadConflictMock(repo string, extraSequences map[string][]sequenceEntry) *SequenceMockRunner {
	sequences := map[string][]sequenceEntry{
		"api graphql": {
			{err: errors.New(headConflictMsg)},
			{response: []byte(`{"data":{"createCommitOnBranch":{"commit":{"oid":"final-sha"}}}}`)},
		},
	}
	maps.Copy(sequences, extraSequences)
	return &SequenceMockRunner{
		MockRunner: gh.MockRunner{
			Responses: map[string][]byte{
				fmt.Sprintf("repo view %s --json defaultBranchRef --jq .defaultBranchRef.name", repo): []byte("main"),
			},
			Errors: map[string]error{},
		},
		DefaultResponse: []byte(`{"data":{"createCommitOnBranch":{"commit":{"oid":"new-sha"}}}}`),
		sequences:       sequences,
		callCounts:      make(map[string]int),
	}
}

func applyOneChange(t *testing.T, runner gh.Runner, repo string, opts ApplyOptions) {
	t.Helper()
	p := NewProcessor(runner, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
	changes := []Change{
		{
			FileSetID: opts.FileSetID,
			Target:    repo,
			Path:      ".github/ci.yml",
			Type:      ChangeUpdate,
			Desired:   "name: CI",
		},
	}

	results := p.Apply(context.Background(), changes, opts, noopProgressReporter{})

	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Err != nil {
		t.Fatalf("expected success after retry, got error: %v", results[0].Err)
	}
}

func TestApply_RetryOnHeadConflict_Push(t *testing.T) {
	repo := "owner/repo"
	mainRef := "api repos/owner/repo/git/ref/heads/main "
	mock := newHeadConflictMock(repo, map[string][]sequenceEntry{
		mainRef: {{response: []byte("head123")}, {response: []byte("head456")}},
	})

	applyOneChange(t, mock, repo, ApplyOptions{FileSetID: "test", Via: manifest.ViaPush})

	if got := mock.callCounts["api graphql"]; got != 2 {
		t.Errorf("expected 2 graphql calls (1 conflict + 1 retry), got %d", got)
	}
	if got := mock.callCounts[mainRef]; got != 2 {
		t.Errorf("expected 2 default branch HEAD fetches (initial + retry), got %d", got)
	}
}

func TestApply_RetryOnHeadConflict_PullRequestRefetchesPRBranch(t *testing.T) {
	repo := "owner/repo"
	mainRef := "api repos/owner/repo/git/ref/heads/main "
	prRef := "api repos/owner/repo/git/ref/heads/gh-infra/sync-test "
	mock := newHeadConflictMock(repo, map[string][]sequenceEntry{
		mainRef: {{response: []byte("head123")}},
		prRef:   {{response: []byte("pr-head456")}},
	})

	applyOneChange(t, mock, repo, ApplyOptions{FileSetID: "test", Via: manifest.ViaPullRequest})

	if got := mock.callCounts["api graphql"]; got != 2 {
		t.Errorf("expected 2 graphql calls (1 conflict + 1 retry), got %d", got)
	}
	if got := mock.callCounts[mainRef]; got != 1 {
		t.Errorf("expected default branch HEAD fetched once (initial only), got %d", got)
	}
	if got := mock.callCounts[prRef]; got != 1 {
		t.Errorf("expected PR branch HEAD fetched once (retry), got %d", got)
	}
}

// ---------------------------------------------------------------------------
// Noop commit guard tests
// ---------------------------------------------------------------------------

const treesPostKey = "api repos/owner/repo/git/trees --method POST --input - --jq .sha"

// commitTreeKey returns the mock key for fetching a commit's tree SHA.
func commitTreeKey(sha string) string {
	return fmt.Sprintf("api repos/owner/repo/git/commits/%s --jq .tree.sha", sha)
}

// newNoopGuardMock returns a runner for owner/repo whose default branch HEAD is
// head123 with tree base-tree, and whose tree creation returns newTree.
func newNoopGuardMock(newTree string) *gh.MockRunner {
	return &gh.MockRunner{
		Responses: map[string][]byte{
			"repo view owner/repo --json defaultBranchRef --jq .defaultBranchRef.name": []byte("main"),
			"api repos/owner/repo/git/ref/heads/main --jq .object.sha":                 []byte("head123"),
			commitTreeKey("head123"): []byte("base-tree\n"),
			treesPostKey:             []byte(newTree + "\n"),
		},
		Errors: map[string]error{},
	}
}

func applyChanges(t *testing.T, runner gh.Runner, changes []Change, opts ApplyOptions) []ApplyResult {
	t.Helper()
	p := NewProcessor(runner, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
	results := p.Apply(context.Background(), changes, opts, noopProgressReporter{})
	if len(results) != len(changes) {
		t.Fatalf("expected %d results, got %d", len(changes), len(results))
	}
	for _, r := range results {
		if r.Err != nil {
			t.Fatalf("unexpected error: %v", r.Err)
		}
	}
	return results
}

func countCalls(calls [][]string, prefix string) int {
	n := 0
	for _, c := range flattenCalls(calls) {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func TestApply_NoopCommit_Push(t *testing.T) {
	mock := newNoopGuardMock("base-tree")
	changes := []Change{
		{Target: "owner/repo", Path: "Justfile", Type: ChangeUpdate, Desired: "build:\n\tgo build\n"},
		{Target: "owner/repo", Path: "old.txt", Type: ChangeDelete},
	}

	results := applyChanges(t, mock, changes, ApplyOptions{FileSetID: "test", Via: manifest.ViaPush})

	for _, r := range results {
		if !r.Skipped {
			t.Errorf("%s: expected Skipped result", r.Change.Path)
		}
	}
	if n := countCalls(mock.Called, "api graphql"); n != 0 {
		t.Errorf("expected no commit mutation, got %d", n)
	}

	// Verify the tree request: base_tree is the HEAD tree, updates carry
	// content with mode 100644, deletes carry an explicit null sha.
	var body []byte
	for i, c := range flattenCalls(mock.Called) {
		if c == treesPostKey {
			body = mock.CalledStdin[i]
		}
	}
	if body == nil {
		t.Fatal("expected a tree creation request")
	}
	var req struct {
		BaseTree string           `json:"base_tree"`
		Tree     []map[string]any `json:"tree"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("failed to parse tree request: %v", err)
	}
	if req.BaseTree != "base-tree" {
		t.Errorf("base_tree = %q, want base-tree", req.BaseTree)
	}
	if len(req.Tree) != 2 {
		t.Fatalf("expected 2 tree entries, got %d", len(req.Tree))
	}
	update, del := req.Tree[0], req.Tree[1]
	if update["path"] != "Justfile" || update["mode"] != "100644" || update["type"] != "blob" || update["content"] != "build:\n\tgo build\n" {
		t.Errorf("unexpected update entry: %v", update)
	}
	sha, ok := del["sha"]
	if del["path"] != "old.txt" || !ok || sha != nil {
		t.Errorf("delete entry must carry \"sha\": null, got: %v", del)
	}
	if _, ok := del["content"]; ok {
		t.Errorf("delete entry must not carry content, got: %v", del)
	}
}

func TestIsNoopCommit_ExecutableUsesMode100755(t *testing.T) {
	mock := newNoopGuardMock("base-tree")
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
	changes := []Change{{Path: ".hooks/pre-commit", Type: ChangeUpdate, Desired: "#!/bin/sh\n", Mode: ModeExecutable, CurrentMode: ModeExecutable}}

	if !p.isNoopCommit(context.Background(), "owner/repo", "head123", changes) {
		t.Fatal("expected noop when the created tree matches HEAD")
	}

	var req struct {
		Tree []map[string]any `json:"tree"`
	}
	for i, c := range flattenCalls(mock.Called) {
		if c == treesPostKey {
			if err := json.Unmarshal(mock.CalledStdin[i], &req); err != nil {
				t.Fatalf("failed to parse tree request: %v", err)
			}
		}
	}
	if len(req.Tree) != 1 || req.Tree[0]["mode"] != "100755" {
		t.Errorf("expected a single entry with mode 100755, got %v", req.Tree)
	}
}

func TestApply_NoopCommit_PullRequest(t *testing.T) {
	mock := newNoopGuardMock("base-tree")
	changes := []Change{
		{Target: "owner/repo", Path: "Justfile", Type: ChangeUpdate, Desired: "build:\n"},
	}

	results := applyChanges(t, mock, changes, ApplyOptions{FileSetID: "test", Via: manifest.ViaPullRequest})

	if !results[0].Skipped {
		t.Error("expected Skipped result")
	}
	if results[0].PRURL != "" {
		t.Errorf("expected no PR URL, got %q", results[0].PRURL)
	}
	for _, prefix := range []string{"api repos/owner/repo/git/refs", "api graphql", "pr create"} {
		if n := countCalls(mock.Called, prefix); n != 0 {
			t.Errorf("expected no %q call for a noop, got %d", prefix, n)
		}
	}
}

func TestApply_NoopCommit_ChangedTreeCommits(t *testing.T) {
	for _, via := range []string{manifest.ViaPush, manifest.ViaPullRequest} {
		t.Run(via, func(t *testing.T) {
			mock := newNoopGuardMock("new-tree")
			changes := []Change{
				{Target: "owner/repo", Path: "Justfile", Type: ChangeUpdate, Desired: "build:\n"},
			}

			results := applyChanges(t, mock, changes, ApplyOptions{FileSetID: "test", Via: via})

			if results[0].Skipped {
				t.Error("expected commit, got Skipped result")
			}
			if n := countCalls(mock.Called, "api graphql"); n != 1 {
				t.Errorf("expected 1 commit mutation, got %d", n)
			}
			if via == manifest.ViaPullRequest {
				if n := countCalls(mock.Called, "pr create"); n != 1 {
					t.Errorf("expected PR to be opened, got %d pr create calls", n)
				}
			}
		})
	}
}

func TestApply_NoopCommit_CheckErrorFallsBackToCommit(t *testing.T) {
	tests := []struct {
		name  string
		setup func(m *gh.MockRunner)
	}{
		{
			name: "commit fetch fails",
			setup: func(m *gh.MockRunner) {
				m.Errors[commitTreeKey("head123")] = errors.New("HTTP 502")
			},
		},
		{
			name: "tree creation fails",
			setup: func(m *gh.MockRunner) {
				m.Errors[treesPostKey] = errors.New("HTTP 422")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := newNoopGuardMock("base-tree")
			tt.setup(mock)
			changes := []Change{
				{Target: "owner/repo", Path: "Justfile", Type: ChangeUpdate, Desired: "build:\n"},
			}

			results := applyChanges(t, mock, changes, ApplyOptions{FileSetID: "test", Via: manifest.ViaPush})

			if results[0].Skipped {
				t.Error("expected commit on check failure, got Skipped result")
			}
			if n := countCalls(mock.Called, "api graphql"); n != 1 {
				t.Errorf("expected 1 commit mutation, got %d", n)
			}
		})
	}
}

func TestApply_NoopCommit_NonUTF8SkipsCheck(t *testing.T) {
	mock := newNoopGuardMock("base-tree")
	changes := []Change{
		{Target: "owner/repo", Path: "bin.dat", Type: ChangeUpdate, Desired: "\xff\xfe"},
	}

	results := applyChanges(t, mock, changes, ApplyOptions{FileSetID: "test", Via: manifest.ViaPush})

	if results[0].Skipped {
		t.Error("expected commit for non-UTF-8 content, got Skipped result")
	}
	if n := countCalls(mock.Called, treesPostKey); n != 0 {
		t.Errorf("expected no tree creation for non-UTF-8 content, got %d", n)
	}
}

func TestApply_NoopCommit_RecheckAfterHeadConflict(t *testing.T) {
	// The first check sees a changed tree and commits; the commit hits a HEAD
	// conflict because a concurrent commit (head456) already stored the same
	// content. The recheck against head456 finds no change and skips the retry.
	repo := "owner/repo"
	mainRef := "api repos/owner/repo/git/ref/heads/main "
	mock := newHeadConflictMock(repo, map[string][]sequenceEntry{
		mainRef: {{response: []byte("head123")}, {response: []byte("head456")}},
	})
	mock.Responses[commitTreeKey("head123")] = []byte("tree-old")
	mock.Responses[commitTreeKey("head456")] = []byte("tree-new")
	mock.Responses[treesPostKey] = []byte("tree-new")

	changes := []Change{
		{Target: repo, Path: ".github/ci.yml", Type: ChangeUpdate, Desired: "name: CI"},
	}
	results := applyChanges(t, mock, changes, ApplyOptions{FileSetID: "test", Via: manifest.ViaPush})

	if !results[0].Skipped {
		t.Error("expected Skipped result after recheck")
	}
	if got := mock.callCounts["api graphql"]; got != 1 {
		t.Errorf("expected 1 graphql call (conflict only, retry skipped), got %d", got)
	}
	if n := countCalls(mock.Called, treesPostKey); n != 2 {
		t.Errorf("expected 2 tree checks (initial + recheck), got %d", n)
	}
}

// recordingTracker records per-target errors reported during Plan.
type recordingTracker struct {
	mu     sync.Mutex
	errors map[string][]error
}

func (r *recordingTracker) UpdateStatus(string, string) {}
func (r *recordingTracker) Done(string, PlanSummary)    {}
func (r *recordingTracker) Error(name string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.errors == nil {
		r.errors = map[string][]error{}
	}
	r.errors[name] = append(r.errors[name], err)
}

func TestPlan_FetchErrorSkipsRepo(t *testing.T) {
	// A fetch error other than 404 must not be read as "file missing":
	// planning a create there could overwrite a file that already exists.
	tests := []struct {
		name  string
		entry manifest.FileEntry
	}{
		{"additive", manifest.FileEntry{Path: ".github/ci.yml", Content: "name: CI"}},
		{"create_only", manifest.FileEntry{Path: ".github/ci.yml", Content: "name: CI", Reconcile: manifest.ReconcileCreateOnly}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &gh.MockRunner{
				Responses: map[string][]byte{},
				Errors: map[string]error{
					contentsKey("owner/repo", ".github/ci.yml"): gh.ErrForbidden,
				},
			}
			p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
			tracker := &recordingTracker{}

			changes, err := p.Plan(context.Background(), makeFileSet("owner", "repo", []manifest.FileEntry{tt.entry}), "", tracker)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(changes) != 0 {
				t.Errorf("expected no changes for a repo that failed to fetch, got %+v", changes)
			}
			errs := tracker.errors["owner/repo"]
			if len(errs) != 1 || !errors.Is(errs[0], gh.ErrForbidden) {
				t.Errorf("expected one ErrForbidden reported for owner/repo, got %v", errs)
			}
		})
	}
}

func TestPlan_AuthoritativeListErrorSkipsRepo(t *testing.T) {
	mock := &gh.MockRunner{
		Responses: map[string][]byte{
			contentsKey("owner/repo", "config/file1.yml"): contentsJSON("content1", "sha1"),
		},
		Errors: map[string]error{
			contentsKey("owner/repo", "config"): gh.ErrForbidden,
		},
	}
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
	tracker := &recordingTracker{}
	fileSets := makeFileSet("owner", "repo", []manifest.FileEntry{
		{Path: "config/file1.yml", Content: "content1", Reconcile: manifest.ReconcileAuthoritative, DirScope: "config"},
	})

	changes, err := p.Plan(context.Background(), fileSets, "", tracker)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(changes) != 0 {
		t.Errorf("expected no changes when the directory listing fails, got %+v", changes)
	}
	errs := tracker.errors["owner/repo"]
	if len(errs) != 1 || !errors.Is(errs[0], gh.ErrForbidden) {
		t.Errorf("expected one ErrForbidden reported for owner/repo, got %v", errs)
	}
}

func TestApplyToEmptyRepo_MultiLineMessageKeepsPathInHeadline(t *testing.T) {
	mock := &WildcardMockRunner{MockRunner: gh.MockRunner{Responses: map[string][]byte{}, Errors: map[string]error{}}}
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
	changes := []Change{{Path: ".github/ci.yml", Type: ChangeCreate, Desired: "name: CI"}}
	opts := ApplyOptions{CommitMessage: "ci: sync CI workflow\n\nSource: <% .Source.URL %>", SourceURL: "https://example.com/pull/1"}

	if err := p.applyToEmptyRepo(context.Background(), "owner/repo", changes, opts); err != nil {
		t.Fatal(err)
	}

	want := "message=ci: sync CI workflow: .github/ci.yml\n\nSource: https://example.com/pull/1"
	if len(mock.Called) != 1 || !strings.Contains(strings.Join(mock.Called[0], "\x00"), want) {
		t.Errorf("expected Contents API call with %q, got %q", want, mock.Called)
	}
}

func TestPlan_MessageTemplateErrorFailsPlan(t *testing.T) {
	mock := &gh.MockRunner{}
	p := NewProcessor(mock, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
	fileSets := makeFileSet("owner", "repo", []manifest.FileEntry{
		{Path: ".github/ci.yml", Content: "name: CI"},
	})
	fileSets[0].Spec.PRBody = "Sync for <% .Repo.Nme %>"

	_, err := p.Plan(context.Background(), fileSets, "", nil)
	if err == nil || !strings.Contains(err.Error(), "pr_body for owner/repo") {
		t.Fatalf("expected a pr_body template error from plan, got %v", err)
	}
	if len(mock.Called) != 0 {
		t.Errorf("expected no API calls before the error, got %v", mock.Called)
	}
}

// The tracker shows the error that stops planning, so it names the file.
func TestPlan_TemplateErrorNamesTheFile(t *testing.T) {
	for _, tt := range []struct {
		name  string
		entry manifest.FileEntry
		want  string
	}{
		{"content", manifest.FileEntry{Path: "a.txt", Content: "<% if %>"}, "template a.txt for owner/repo"},
		{"path", manifest.FileEntry{Path: "<% if %>.txt", Content: "x"}, "template path <% if %>.txt for owner/repo"},
		{"patch", manifest.FileEntry{Path: "a.txt", Content: "x\n", Patches: []string{"--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-nomatch\n+y\n"}}, "patch a.txt for owner/repo"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := NewProcessor(&gh.MockRunner{}, ui.NewStandardPrinterWith(&bytes.Buffer{}, &bytes.Buffer{}))
			tracker := &recordingTracker{}
			_, err := p.Plan(context.Background(), makeFileSet("owner", "repo", []manifest.FileEntry{tt.entry}), "", tracker)
			if err == nil {
				t.Fatal("expected an error")
			}
			errs := tracker.errors["owner/repo"]
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), tt.want) {
				t.Errorf("tracker errors = %v, want one containing %q", errs, tt.want)
			}
		})
	}
}
