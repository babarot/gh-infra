package manifest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/babarot/go-yaml/v2"
)

// ParsePath parses a file or directory and returns all Repository resources.
// For backward compatibility, this only returns repositories.
func ParsePath(path string) ([]*Repository, error) {
	result, err := ParseAll(path)
	if err != nil {
		return nil, err
	}
	return result.Repositories, nil
}

// ParseOptions controls parsing behavior.
type ParseOptions struct {
	FailOnUnknown bool            // Error on files with unknown Kind (default: skip)
	Resolver      *SourceResolver // Source resolver for File/FileSet entries (required when parsing File/FileSet kinds)
	// SkipRemoteSources leaves github:// sources unresolved (no API call).
	// The result is only fit for validation and for selecting documents by
	// their local dependencies, not for planning.
	SkipRemoteSources bool
	// Context cancels fetching github:// sources; nil means no cancellation.
	Context context.Context
}

func (o ParseOptions) context() context.Context {
	if o.Context == nil {
		return context.Background()
	}
	return o.Context
}

// resolver returns the source resolver to use, honoring SkipRemoteSources.
func (o ParseOptions) resolver() *SourceResolver {
	if !o.SkipRemoteSources || o.Resolver == nil {
		return o.Resolver
	}
	r := *o.Resolver
	r.skipRemote = true
	return &r
}

// localDeps returns the local files and directories that files read when
// resolved: local source: paths and patch file paths, absolute and cleaned.
func localDeps(files []FileEntry, yamlDir string) []string {
	abs := func(p string) string {
		if !filepath.IsAbs(p) {
			p = filepath.Join(yamlDir, p)
		}
		return filepath.Clean(p)
	}
	var deps []string
	for _, f := range files {
		if f.Source != "" && !strings.HasPrefix(f.Source, githubScheme) {
			deps = append(deps, abs(f.Source))
		}
		for _, p := range f.Patches {
			if !strings.ContainsRune(p, '\n') {
				deps = append(deps, abs(p))
			}
		}
	}
	return deps
}

// ParseAll parses a file or directory and returns all resources (Repository + FileSet).
func ParseAll(path string, opts ...ParseOptions) (*ParseResult, error) {
	var opt ParseOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, displayPathError(err)
	}

	if !info.IsDir() {
		return parseFileAll(path, opt)
	}

	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("read dir %s: %w", DisplayPath(path), displayPathError(err))
	}

	result := &ParseResult{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := filepath.Ext(entry.Name())
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		parsed, err := parseFileAll(filepath.Join(path, entry.Name()), opt)
		if err != nil {
			return nil, err
		}
		result.Repositories = append(result.Repositories, parsed.Repositories...)
		result.FileSets = append(result.FileSets, parsed.FileSets...)
		result.RepositoryDocs = append(result.RepositoryDocs, parsed.RepositoryDocs...)
		result.FileDocs = append(result.FileDocs, parsed.FileDocs...)
		result.Warnings = append(result.Warnings, parsed.Warnings...)
	}
	return result, nil
}

func parseFileAll(path string, opt ParseOptions) (*ParseResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", DisplayPath(path), displayPathError(err))
	}
	defer f.Close()

	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", DisplayPath(path), displayPathError(err))
	}

	docs := splitDocuments(data)
	result := &ParseResult{}

	for i, docData := range docs {
		parsed, err := parseDocument(docData, path, i+1, opt)
		if err != nil {
			return nil, err
		}
		result.Repositories = append(result.Repositories, parsed.Repositories...)
		result.FileSets = append(result.FileSets, parsed.FileSets...)
		result.RepositoryDocs = append(result.RepositoryDocs, parsed.RepositoryDocs...)
		result.FileDocs = append(result.FileDocs, parsed.FileDocs...)
		result.Warnings = append(result.Warnings, parsed.Warnings...)
	}

	return result, nil
}

// splitDocuments splits YAML data at each line starting with "---", returning
// one []byte per document. Empty documents are skipped. A document keeps its
// last line break, which a block scalar at its end is read with. Blank lines
// and spaces stand in for what is before it, so that errors give positions in
// the file.
func splitDocuments(data []byte) [][]byte {
	var docs [][]byte
	for start := 0; start < len(data); {
		end := len(data)
		if i := bytes.Index(data[start:], []byte("\n---")); i >= 0 {
			end = start + i + 1
		}
		part := data[start:end]
		separator := ""
		if start > 0 {
			part = part[len("---"):]
			if bytes.IndexAny(part, " \t\r\n") == 0 {
				separator = "   "
			}
		}
		if len(bytes.TrimSpace(part)) > 0 {
			lines := strings.Repeat("\n", bytes.Count(data[:start], []byte("\n")))
			docs = append(docs, append([]byte(lines+separator), part...))
		}
		start = end
	}
	return docs
}

// CheckRepositories reads a Repository or RepositorySet, the document docIndex
// (from 0) of the manifest file data, as ParseAll does, and returns the error
// ParseAll would, without the file's name.
func CheckRepositories(data []byte, docIndex int) error {
	docs := splitDocuments(data)
	if docIndex >= len(docs) {
		return fmt.Errorf("document %d of the file cannot be found", docIndex+1)
	}
	_, err := parseDocument(docs[docIndex], "", docIndex+1, ParseOptions{})
	if inner := errors.Unwrap(err); inner != nil {
		return inner
	}
	return err
}

// parseDocument parses a single YAML document within a file.
// docNum is the 1-based document index.
func parseDocument(data []byte, path string, docNum int, opt ParseOptions) (*ParseResult, error) {
	var doc Document
	if err := yaml.Unmarshal(data, &doc); err != nil {
		if !opt.FailOnUnknown && isOtherYAML(data) {
			return &ParseResult{}, nil
		}
		return nil, fmt.Errorf("parse %s: %w", DisplayPath(path), err)
	}

	result := &ParseResult{}

	docIndex := docNum - 1 // convert 1-based to 0-based

	switch doc.Kind {
	case KindRepository:
		repos, warnings, err := parseRepository(data, path)
		if err != nil {
			return nil, err
		}
		result.Repositories = repos
		result.Warnings = append(result.Warnings, warnings...)
		for _, r := range repos {
			result.RepositoryDocs = append(result.RepositoryDocs, &RepositoryDocument{
				Resource:   r,
				SourcePath: path,
				DocIndex:   docIndex,
			})
		}
	case KindRepositorySet:
		repos, docs, warnings, err := parseRepositorySet(data, path, docIndex)
		if err != nil {
			return nil, err
		}
		result.Repositories = repos
		result.RepositoryDocs = docs
		result.Warnings = append(result.Warnings, warnings...)
	case KindFile:
		if opt.Resolver == nil {
			return nil, fmt.Errorf("%s: ParseOptions.Resolver is required for File kind", DisplayPath(path))
		}
		fs, warnings, deps, err := parseFile(opt.context(), data, path, opt.resolver())
		if err != nil {
			return nil, err
		}
		result.FileSets = []*FileSet{fs}
		result.FileDocs = []*FileDocument{{Resource: fs, SourcePath: path, DocIndex: docIndex, Files: fs.Spec.Files, LocalDeps: deps}}
		result.Warnings = append(result.Warnings, warnings...)
	case KindFileSet:
		if opt.Resolver == nil {
			return nil, fmt.Errorf("%s: ParseOptions.Resolver is required for FileSet kind", DisplayPath(path))
		}
		fs, warnings, deps, err := parseFileSet(opt.context(), data, path, opt.resolver())
		if err != nil {
			return nil, err
		}
		result.FileSets = []*FileSet{fs}
		result.FileDocs = []*FileDocument{{Resource: fs, SourcePath: path, DocIndex: docIndex, Files: fs.Spec.Files, LocalDeps: deps}}
		result.Warnings = append(result.Warnings, warnings...)
	default:
		if opt.FailOnUnknown {
			return nil, fmt.Errorf("%s: unknown kind %q", DisplayPath(path), doc.Kind)
		}
	}

	var target any
	switch doc.Kind {
	case KindRepository:
		target = new(Repository)
	case KindRepositorySet:
		target = new(RepositorySet)
	case KindFile:
		target = new(File)
	case KindFileSet:
		target = new(FileSet)
	}
	if target != nil {
		result.Warnings = append(result.Warnings, unquotedScalarWarnings(data, DisplayPath(path), target)...)
	}

	return result, nil
}

// isOtherYAML reports whether the root of a document is not a mapping, so that
// it is no manifest but the file of another tool. A list with a manifest in it
// is a manifest written wrong.
func isOtherYAML(data []byte) bool {
	var root any
	if err := yaml.Unmarshal(data, &root); err != nil {
		return false
	}
	switch root := root.(type) {
	case map[string]any:
		return false
	case []any:
		return !slices.ContainsFunc(root, func(item any) bool {
			m, _ := item.(map[string]any)
			apiVersion, _ := m["apiVersion"].(string)
			return strings.HasPrefix(apiVersion, "gh-infra/")
		})
	}
	return true
}

func parseRepository(data []byte, path string) ([]*Repository, []string, error) {
	var repo Repository
	if err := yaml.NewDecoder(bytes.NewReader(data), yaml.DisallowUnknownField()).Decode(&repo); err != nil {
		return nil, nil, fmt.Errorf("parse Repository in %s: %w", DisplayPath(path), err)
	}
	if err := repo.Validate(); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", DisplayPath(path), err)
	}
	return []*Repository{&repo}, repositoryWarnings(repo.Spec), nil
}

func parseRepositorySet(data []byte, path string, docIndex int) ([]*Repository, []*RepositoryDocument, []string, error) {
	var set RepositorySet
	if err := yaml.NewDecoder(bytes.NewReader(data), yaml.DisallowUnknownField()).Decode(&set); err != nil {
		return nil, nil, nil, fmt.Errorf("parse RepositorySet in %s: %w", DisplayPath(path), err)
	}

	var warnings []string
	if set.Defaults != nil {
		warnings = append(warnings, repositoryWarnings(set.Defaults.Spec)...)
	}
	for i := range set.Repositories {
		warnings = append(warnings, repositoryWarnings(set.Repositories[i].Spec)...)
	}

	// Check the defaults on their own, not only as merged into each entry: a
	// value every entry overrides, or the defaults of a set with no entries,
	// would otherwise go unchecked.
	if set.Defaults != nil {
		if err := set.Defaults.Validate(); err != nil {
			return nil, nil, nil, fmt.Errorf("%s: %w", DisplayPath(path), err)
		}
	}
	// Check each entry before merging too: merging keys collections, so a
	// second item with the same key would replace the first silently when
	// the defaults have that collection, and labels and autolinks are keyed
	// ignoring case.
	for i := range set.Repositories {
		if err := set.Repositories[i].Validate(); err != nil {
			return nil, nil, nil, fmt.Errorf("%s: %w", DisplayPath(path), err)
		}
	}

	var repos []*Repository
	var docs []*RepositoryDocument
	for i := range set.Repositories {
		entry := set.Repositories[i]
		originalSpec := entry.Spec // copy before merge
		repo := &Repository{
			APIVersion: set.APIVersion,
			Kind:       KindRepository,
			Metadata: RepositoryMetadata{
				Name:  entry.Name,
				Owner: set.Metadata.Owner,
			},
			Reconcile: mergeReconcile(set.Defaults, entry.Reconcile),
			Spec:      mergeSpecs(set.Defaults, entry.Spec),
		}
		if err := repo.Validate(); err != nil {
			return nil, nil, nil, fmt.Errorf("%s: %w", DisplayPath(path), err)
		}
		warnings = append(warnings, emptyOverrideWarnings(set.Defaults, entry.Spec, repo)...)
		repos = append(repos, repo)
		docs = append(docs, &RepositoryDocument{
			Resource:          repo,
			SourcePath:        path,
			DocIndex:          docIndex,
			FromSet:           true,
			SetEntryIndex:     i,
			DefaultsSpec:      set.Defaults,
			OriginalEntrySpec: &originalSpec,
		})
	}
	return repos, docs, warnings, nil
}

func parseFile(ctx context.Context, data []byte, path string, resolver *SourceResolver) (*FileSet, []string, []string, error) {
	var f File
	if err := yaml.NewDecoder(bytes.NewReader(data), yaml.DisallowUnknownField()).Decode(&f); err != nil {
		return nil, nil, nil, fmt.Errorf("parse File in %s: %w", DisplayPath(path), err)
	}

	if err := f.Validate(); err != nil {
		return nil, nil, nil, fmt.Errorf("%s: %w", DisplayPath(path), err)
	}

	// Expand File into a FileSet with a single repository entry.
	fs := &FileSet{
		APIVersion: f.APIVersion,
		Kind:       KindFileSet,
		SourcePath: path,
		Metadata:   FileSetMetadata{Name: f.Metadata.Name, Owner: f.Metadata.Owner},
		Spec: FileSetSpec{
			Repositories:  []FileSetRepository{{Name: f.Metadata.Name}},
			Files:         f.Spec.Files,
			CommitMessage: f.Spec.CommitMessage,
			Via:           f.Spec.Via,
			Branch:        f.Spec.Branch,
			PRTitle:       f.Spec.PRTitle,
			PRBody:        f.Spec.PRBody,
		},
	}

	if err := fs.Validate(); err != nil {
		return nil, nil, nil, fmt.Errorf("%s: %w", DisplayPath(path), err)
	}

	deps := localDeps(fs.Spec.Files, filepath.Dir(path))

	// Resolve source references (local files, directories, GitHub URLs)
	setOrigins(fs.Spec.Files, false)
	resolved, err := resolver.ResolveFiles(ctx, fs.Spec.Files, filepath.Dir(path))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%s: File %q: %w", DisplayPath(path), f.Metadata.FullName(), err)
	}
	fs.Spec.Files = resolved
	if err := checkFilePaths(fs.Spec.Files); err != nil {
		return nil, nil, nil, fmt.Errorf("%s: %w", DisplayPath(path), err)
	}

	// Collect deprecation warnings
	var warnings []string
	warnings = append(warnings, f.Spec.DeprecationWarnings...)
	warnings = append(warnings, collectFileSetWarnings(fs.Spec)...)

	return fs, warnings, deps, nil
}

func parseFileSet(ctx context.Context, data []byte, path string, resolver *SourceResolver) (*FileSet, []string, []string, error) {
	var fs FileSet
	if err := yaml.NewDecoder(bytes.NewReader(data), yaml.DisallowUnknownField()).Decode(&fs); err != nil {
		return nil, nil, nil, fmt.Errorf("parse FileSet in %s: %w", DisplayPath(path), err)
	}
	fs.SourcePath = path

	if err := fs.Validate(); err != nil {
		return nil, nil, nil, fmt.Errorf("%s: %w", DisplayPath(path), err)
	}

	deps := localDeps(fs.Spec.Files, filepath.Dir(path))
	for _, repo := range fs.Spec.Repositories {
		deps = append(deps, localDeps(repo.Overrides, filepath.Dir(path))...)
	}

	// Resolve source references (local files, directories, GitHub URLs)
	setOrigins(fs.Spec.Files, false)
	resolved, err := resolver.ResolveFiles(ctx, fs.Spec.Files, filepath.Dir(path))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%s: FileSet %q: %w", DisplayPath(path), fs.Identity(), err)
	}
	fs.Spec.Files = resolved
	if err := checkFilePaths(fs.Spec.Files); err != nil {
		return nil, nil, nil, fmt.Errorf("%s: %w", DisplayPath(path), err)
	}

	if err := checkOverrides(fs.Spec.Repositories); err != nil {
		return nil, nil, nil, fmt.Errorf("%s: %w", DisplayPath(path), err)
	}
	for i, repo := range fs.Spec.Repositories {
		if len(repo.Overrides) == 0 {
			continue
		}
		setOrigins(repo.Overrides, true)
		resolved, err := resolver.ResolveFiles(ctx, repo.Overrides, filepath.Dir(path))
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s: FileSet %q: resolve overrides for %s: %w", DisplayPath(path), fs.Identity(), repo.Name, err)
		}
		fs.Spec.Repositories[i].Overrides = resolved
	}
	// With github:// sources left unresolved (SkipRemoteSources), entries
	// and overrides cannot be matched; the manifest is parsed again with
	// them resolved before it is planned.
	if resolver == nil || !resolver.skipRemote {
		for _, repo := range fs.Spec.Repositories {
			if _, err := fs.FilesFor(repo); err != nil {
				return nil, nil, nil, fmt.Errorf("%s: %w", DisplayPath(path), err)
			}
		}
	}

	// Collect deprecation warnings
	warnings := collectFileSetWarnings(fs.Spec)

	return &fs, warnings, deps, nil
}

// emptyOverrideWarnings warns when an entry's [] drops the defaults' entries
// of a collection that is reconciled authoritatively, since every such item
// on the repository is then planned for deletion. Until v0.16.0 an entry's []
// inherited the defaults instead.
func emptyOverrideWarnings(defaults *RepositorySetDefaults, entry RepositorySpec, repo *Repository) []string {
	if defaults == nil {
		return nil
	}
	name := repo.Metadata.FullName()
	var warnings []string
	check := func(field, item string, set bool, entryLen, defaultsLen int, mode string) {
		if set && entryLen == 0 && defaultsLen > 0 && mode == CollectionReconcileAuthoritative {
			warnings = append(warnings, fmt.Sprintf(
				"%s: %s: [] does not inherit the defaults, so with authoritative reconcile every %s on the repository is planned for deletion; remove the line to inherit the defaults",
				name, field, item))
		}
	}
	check("labels", "label", entry.LabelsSet, len(entry.Labels), len(defaults.Spec.Labels), LabelsReconcileMode(repo.Reconcile, repo.Spec.LabelSync))
	check("rulesets", "ruleset", entry.RulesetsSet, len(entry.Rulesets), len(defaults.Spec.Rulesets), RulesetsReconcileMode(repo.Reconcile))
	check("branch_protection", "branch protection rule", entry.BranchProtectionSet, len(entry.BranchProtection), len(defaults.Spec.BranchProtection), BranchProtectionReconcileMode(repo.Reconcile))
	check("autolinks", "autolink", entry.AutolinksSet, len(entry.Autolinks), len(defaults.Spec.Autolinks), AutolinksReconcileMode(repo.Reconcile))
	check("actions_policies", "Actions policy", entry.ActionsPoliciesSet, len(entry.ActionsPolicies), len(defaults.Spec.ActionsPolicies), ActionsPoliciesReconcileMode(repo.Reconcile))
	return warnings
}

// repositoryWarnings warns about each field of spec set that has a
// deprecated tag. The tag gives the message, which the schema shows too.
// The value is not moved (label_sync: reconcile.labels is outside spec),
// so MigrateDeprecated is not used here.
func repositoryWarnings(spec RepositorySpec) []string {
	var warnings []string
	rv := reflect.ValueOf(spec)
	for f := range rv.Type().Fields() {
		if _, ok := f.Tag.Lookup("deprecated"); ok && !rv.FieldByIndex(f.Index).IsZero() {
			warnings = append(warnings, deprecationWarning(f))
		}
	}
	return warnings
}

// collectFileEntryWarnings drains deprecation warnings from all FileEntry instances.
func collectFileEntryWarnings(files []FileEntry) []string {
	var warnings []string
	for _, f := range files {
		warnings = append(warnings, f.DeprecationWarnings...)
	}
	return warnings
}

func collectFileSetWarnings(spec FileSetSpec) []string {
	var warnings []string
	warnings = append(warnings, spec.DeprecationWarnings...)
	warnings = append(warnings, collectFileEntryWarnings(spec.Files)...)
	for _, repo := range spec.Repositories {
		warnings = append(warnings, collectFileEntryWarnings(repo.Overrides)...)
	}
	return warnings
}

// expandDir walks a directory and returns a FileEntry for each file,
// with path relative to destPrefix.
func expandDir(srcDir, destPrefix string) ([]FileEntry, error) {
	var entries []FileEntry
	err := filepath.WalkDir(srcDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		content, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		destPath := rel
		if destPrefix != "" {
			destPath = filepath.Join(destPrefix, rel)
		}
		// Normalize to forward slashes for GitHub paths
		destPath = filepath.ToSlash(destPath)
		entries = append(entries, FileEntry{
			Path:           destPath,
			Content:        string(content),
			OriginalSource: p,
		})
		return nil
	})
	return entries, err
}

// Merge returns the spec of an entry of the set: the entry's own over the
// defaults.
func (d *RepositorySetDefaults) Merge(entry RepositorySpec) RepositorySpec {
	return mergeSpecs(d, entry)
}

// mergeSpecs merges defaults with per-repo overrides. Per-repo values take precedence.
func mergeSpecs(defaults *RepositorySetDefaults, override RepositorySpec) RepositorySpec {
	if defaults == nil {
		return override
	}

	result := defaults.Spec

	if override.Description != nil {
		result.Description = override.Description
	}
	if override.Homepage != nil {
		result.Homepage = override.Homepage
	}
	if override.Visibility != nil {
		result.Visibility = override.Visibility
	}
	if override.Archived != nil {
		result.Archived = override.Archived
	}
	if override.TopicsSet || len(override.Topics) > 0 {
		result.Topics = override.Topics
		result.TopicsSet = true
	}
	if override.Features != nil {
		result.Features = mergeFeatures(result.Features, override.Features)
	}
	if override.MergeStrategy != nil {
		result.MergeStrategy = mergeMergeStrategy(result.MergeStrategy, override.MergeStrategy)
	}
	if override.ReleaseImmutability != nil {
		result.ReleaseImmutability = override.ReleaseImmutability
	}
	if override.Security != nil {
		result.Security = mergeSecurity(result.Security, override.Security)
	}
	if override.Actions != nil {
		result.Actions = mergeActions(result.Actions, override.Actions)
	}
	if override.Pages != nil {
		result.Pages = mergePages(result.Pages, override.Pages)
	}
	// A collection written as [] in an entry means the repository has none:
	// the defaults' entries are not inherited. A non-empty list is merged by
	// key with the defaults; leaving it out inherits them.
	if override.BranchProtectionSet {
		result.BranchProtection = mergeOrEmpty(result.BranchProtection, override.BranchProtection, mergeBranchProtection)
		result.BranchProtectionSet = true
	}
	if override.RulesetsSet {
		result.Rulesets = mergeOrEmpty(result.Rulesets, override.Rulesets, mergeRulesets)
		result.RulesetsSet = true
	}
	if override.ActionsPoliciesSet {
		result.ActionsPolicies = mergeOrEmpty(result.ActionsPolicies, override.ActionsPolicies, mergeActionsPolicies)
		result.ActionsPoliciesSet = true
	}
	if override.SecretsSet {
		result.Secrets = mergeOrEmpty(result.Secrets, override.Secrets, mergeSecrets)
		result.SecretsSet = true
	}
	if override.VariablesSet {
		result.Variables = mergeOrEmpty(result.Variables, override.Variables, mergeVariables)
		result.VariablesSet = true
	}
	if override.AutolinksSet {
		result.Autolinks = mergeOrEmpty(result.Autolinks, override.Autolinks, mergeAutolinks)
		result.AutolinksSet = true
	}
	if override.LabelsSet {
		result.Labels = mergeOrEmpty(result.Labels, override.Labels, mergeLabels)
		result.LabelsSet = true
	}
	if override.EnvironmentsSet {
		result.Environments = mergeOrEmpty(result.Environments, override.Environments, mergeEnvironments)
		result.EnvironmentsSet = true
	}
	if override.LabelSync != nil {
		result.LabelSync = override.LabelSync
	}
	if override.MilestonesSet || len(override.Milestones) > 0 { // replaces the defaults' list
		result.Milestones = override.Milestones
		result.MilestonesSet = true
	}

	return result
}

func mergeReconcile(defaults *RepositorySetDefaults, override *RepositoryReconcile) *RepositoryReconcile {
	var base *RepositoryReconcile
	if defaults != nil {
		base = defaults.Reconcile
	}
	if base == nil {
		return override
	}
	if override == nil {
		result := *base
		return &result
	}

	result := *base
	if override.BranchProtection != nil {
		result.BranchProtection = override.BranchProtection
	}
	if override.Labels != nil {
		result.Labels = override.Labels
	}
	if override.Rulesets != nil {
		result.Rulesets = override.Rulesets
	}
	if override.ActionsPolicies != nil {
		result.ActionsPolicies = override.ActionsPolicies
	}
	if override.Autolinks != nil {
		result.Autolinks = override.Autolinks
	}
	if override.DeploymentBranchPolicies != nil {
		result.DeploymentBranchPolicies = override.DeploymentBranchPolicies
	}
	return &result
}

func mergeFeatures(base, override *Features) *Features {
	if base == nil {
		return override
	}
	if override == nil {
		return base
	}

	result := *base
	if override.Issues != nil {
		result.Issues = override.Issues
	}
	if override.Projects != nil {
		result.Projects = override.Projects
	}
	if override.Wiki != nil {
		result.Wiki = override.Wiki
	}
	if override.Discussions != nil {
		result.Discussions = override.Discussions
	}
	if override.PullRequests != nil {
		result.PullRequests = mergePullRequests(result.PullRequests, override.PullRequests)
	}
	return &result
}

// mergePullRequests merges by field, except that an override that disables
// pull requests does not take creation from base: it only applies while they
// are enabled.
func mergePullRequests(base, override *PullRequests) *PullRequests {
	if base == nil {
		return override
	}
	if override == nil {
		return base
	}
	result := *base
	if override.Enabled != nil {
		result.Enabled = override.Enabled
		if !*override.Enabled {
			result.Creation = nil
		}
	}
	if override.Creation != nil {
		result.Creation = override.Creation
	}
	return &result
}

func mergeMergeStrategy(base, override *MergeStrategy) *MergeStrategy {
	if base == nil {
		return override
	}
	if override == nil {
		return base
	}

	result := *base
	if override.AllowMergeCommit != nil {
		result.AllowMergeCommit = override.AllowMergeCommit
	}
	if override.AllowSquashMerge != nil {
		result.AllowSquashMerge = override.AllowSquashMerge
	}
	if override.AllowRebaseMerge != nil {
		result.AllowRebaseMerge = override.AllowRebaseMerge
	}
	if override.AllowAutoMerge != nil {
		result.AllowAutoMerge = override.AllowAutoMerge
	}
	if override.AllowUpdateBranch != nil {
		result.AllowUpdateBranch = override.AllowUpdateBranch
	}
	if override.AutoDeleteHeadBranches != nil {
		result.AutoDeleteHeadBranches = override.AutoDeleteHeadBranches
	}
	if override.MergeCommitTitle != nil {
		result.MergeCommitTitle = override.MergeCommitTitle
	}
	if override.MergeCommitMessage != nil {
		result.MergeCommitMessage = override.MergeCommitMessage
	}
	if override.SquashMergeCommitTitle != nil {
		result.SquashMergeCommitTitle = override.SquashMergeCommitTitle
	}
	if override.SquashMergeCommitMessage != nil {
		result.SquashMergeCommitMessage = override.SquashMergeCommitMessage
	}
	return &result
}

func mergeSecurity(base, override *Security) *Security {
	if base == nil {
		return override
	}
	if override == nil {
		return base
	}
	result := *base
	if override.VulnerabilityAlerts != nil {
		result.VulnerabilityAlerts = override.VulnerabilityAlerts
	}
	if override.AutomatedSecurityFixes != nil {
		result.AutomatedSecurityFixes = override.AutomatedSecurityFixes
	}
	if override.PrivateVulnerabilityReporting != nil {
		result.PrivateVulnerabilityReporting = override.PrivateVulnerabilityReporting
	}
	if override.SecretScanning != nil {
		result.SecretScanning = override.SecretScanning
	}
	if override.SecretScanningPushProtection != nil {
		result.SecretScanningPushProtection = override.SecretScanningPushProtection
	}
	if override.CodeScanningDefaultSetup != nil {
		result.CodeScanningDefaultSetup = override.CodeScanningDefaultSetup
	}
	return &result
}

// mergePages merges by field; a source replaces the defaults' as a whole.
// An entry that builds with a workflow does not inherit the defaults'
// source, which only a legacy site has.
func mergePages(base, override *Pages) *Pages {
	if base == nil {
		return override
	}
	result := *base
	if override.BuildType != nil {
		result.BuildType = override.BuildType
		if *override.BuildType == PagesBuildTypeWorkflow {
			result.Source = nil
		}
	}
	if override.Source != nil {
		result.Source = override.Source
	}
	if override.CNAME != nil {
		result.CNAME = override.CNAME
	}
	if override.HTTPSEnforced != nil {
		result.HTTPSEnforced = override.HTTPSEnforced
	}
	return &result
}

func mergeActions(base, override *Actions) *Actions {
	if base == nil {
		return override
	}
	if override == nil {
		return base
	}
	result := *base
	if override.Enabled != nil {
		result.Enabled = override.Enabled
	}
	if override.AllowedActions != nil {
		result.AllowedActions = override.AllowedActions
	}
	if override.SHAPinningRequired != nil {
		result.SHAPinningRequired = override.SHAPinningRequired
	}
	if override.WorkflowPermissions != nil {
		result.WorkflowPermissions = override.WorkflowPermissions
	}
	if override.CanApprovePullRequests != nil {
		result.CanApprovePullRequests = override.CanApprovePullRequests
	}
	if override.ForkPRApproval != nil {
		result.ForkPRApproval = override.ForkPRApproval
	}
	if override.SelectedActions != nil {
		result.SelectedActions = mergeSelectedActions(result.SelectedActions, override.SelectedActions)
	}
	if override.ForkPRWorkflows != nil {
		result.ForkPRWorkflows = mergeForkPRWorkflows(result.ForkPRWorkflows, override.ForkPRWorkflows)
	}
	return &result
}

// mergeByKey merges two slices by a string key derived from each entry. Entries
// from override with a matching key in base replace the base entry; new entries
// are appended. Order of base entries is preserved.
func mergeByKey[T any](base, override []T, key func(T) string) []T {
	return mergeByKeyWith(base, override, key, func(_, o T) T { return o })
}

// mergeByKeyWith is like mergeByKey but combines matching entries through a
// caller-supplied merge function instead of replacing them.
func mergeByKeyWith[T any](base, override []T, key func(T) string, merge func(base, override T) T) []T {
	if len(base) == 0 {
		return override
	}
	if len(override) == 0 {
		return base
	}

	index := make(map[string]int, len(base))
	result := make([]T, len(base))
	copy(result, base)
	for i, x := range result {
		index[key(x)] = i
	}

	for _, x := range override {
		k := key(x)
		if i, ok := index[k]; ok {
			result[i] = merge(result[i], x)
		} else {
			index[k] = len(result)
			result = append(result, x)
		}
	}
	return result
}

// mergeOrEmpty returns an empty collection when override is empty (the entry
// wrote []), and merges override into base otherwise.
func mergeOrEmpty[T any](base, override []T, merge func(base, override []T) []T) []T {
	if len(override) == 0 {
		return []T{}
	}
	return merge(base, override)
}

// mergeAutolinks merges two autolink slices by prefix, ignoring case as
// GitHub does.
func mergeAutolinks(base, override []Autolink) []Autolink {
	return mergeByKey(base, override, func(a Autolink) string { return strings.ToLower(a.KeyPrefix) })
}

// mergeLabels merges two label slices by name, ignoring case as GitHub does.
// Override labels take precedence (including the casing of the name) for
// entries with the same name; new labels are appended.
func mergeLabels(base, override []Label) []Label {
	return mergeByKey(base, override, func(l Label) string { return strings.ToLower(l.Name) })
}

// mergeBranchProtection merges two branch protection slices by pattern.
// Same-pattern entries are merged at the field level; new patterns are appended.
func mergeBranchProtection(base, override []BranchProtection) []BranchProtection {
	return mergeByKeyWith(base, override,
		func(bp BranchProtection) string { return bp.Pattern },
		MergeBranchProtection,
	)
}

// MergeBranchProtection returns the branch protection rule of an entry of a
// set over the defaults' for the same pattern.
func MergeBranchProtection(base, override BranchProtection) BranchProtection {
	result := base
	if override.RequiredReviews != nil {
		result.RequiredReviews = override.RequiredReviews
	}
	if override.DismissStaleReviews != nil {
		result.DismissStaleReviews = override.DismissStaleReviews
	}
	if override.RequireCodeOwnerReviews != nil {
		result.RequireCodeOwnerReviews = override.RequireCodeOwnerReviews
	}
	if override.RequireStatusChecks != nil {
		// strict is a plain bool and comes from the entry; contexts only
		// when the entry sets them, so a set-level list is not lost.
		sc := *override.RequireStatusChecks
		if sc.Contexts == nil && base.RequireStatusChecks != nil {
			sc.Contexts = base.RequireStatusChecks.Contexts
		}
		result.RequireStatusChecks = &sc
	}
	if override.EnforceAdmins != nil {
		result.EnforceAdmins = override.EnforceAdmins
	}
	if override.RestrictPushes != nil {
		result.RestrictPushes = override.RestrictPushes
	}
	if override.AllowForcePushes != nil {
		result.AllowForcePushes = override.AllowForcePushes
	}
	if override.AllowDeletions != nil {
		result.AllowDeletions = override.AllowDeletions
	}
	return result
}

// mergeRulesets merges two ruleset slices by name. Override rulesets take precedence
// for entries with the same name; new rulesets are appended.
func mergeRulesets(base, override []Ruleset) []Ruleset {
	return mergeByKey(base, override, func(rs Ruleset) string { return rs.Name })
}

// mergeActionsPolicies merges two Actions policy slices by name. Override
// policies take precedence for entries with the same name; new policies are
// appended.
func mergeActionsPolicies(base, override []ActionsPolicy) []ActionsPolicy {
	return mergeByKey(base, override, func(p ActionsPolicy) string { return p.Name })
}

// mergeSecrets merges two secret slices by name. Override secrets take precedence
// for entries with the same name; new secrets are appended.
func mergeSecrets(base, override []Secret) []Secret {
	return mergeByKey(base, override, func(s Secret) string { return s.Name })
}

// mergeVariables merges two variable slices by name. Override variables take precedence
// for entries with the same name; new variables are appended.
func mergeVariables(base, override []Variable) []Variable {
	return mergeByKey(base, override, func(v Variable) string { return v.Name })
}

// mergeEnvironments merges two environment slices by name, ignoring case as
// GitHub does. Same-name entries are merged field by field; reviewers and
// deployment_branch_policy are each replaced as a whole, and variables and
// secrets are merged by name.
func mergeEnvironments(base, override []Environment) []Environment {
	return mergeByKeyWith(base, override,
		func(e Environment) string { return strings.ToLower(e.Name) },
		MergeEnvironment,
	)
}

// MergeEnvironment returns the environment of an entry of a set over the
// defaults' of the same name.
func MergeEnvironment(base, override Environment) Environment {
	result := base
	result.Name = override.Name
	if override.WaitTimer != nil {
		result.WaitTimer = override.WaitTimer
	}
	if override.PreventSelfReview != nil {
		result.PreventSelfReview = override.PreventSelfReview
	}
	if override.CanAdminsBypass != nil {
		result.CanAdminsBypass = override.CanAdminsBypass
	}
	if override.HasReviewers() {
		result.Reviewers = override.Reviewers
		result.ReviewersSet = true
	}
	if override.DeploymentBranchPolicy != nil {
		result.DeploymentBranchPolicy = override.DeploymentBranchPolicy
	}
	if override.VariablesSet || len(override.Variables) > 0 {
		result.Variables = mergeOrEmpty(result.Variables, override.Variables, mergeVariables)
		result.VariablesSet = true
	}
	if override.SecretsSet || len(override.Secrets) > 0 {
		result.Secrets = mergeOrEmpty(result.Secrets, override.Secrets, mergeSecrets)
		result.SecretsSet = true
	}
	return result
}

func mergeSelectedActions(base, override *SelectedActions) *SelectedActions {
	if base == nil {
		return override
	}
	if override == nil {
		return base
	}
	result := *base
	if override.GithubOwnedAllowed != nil {
		result.GithubOwnedAllowed = override.GithubOwnedAllowed
	}
	if override.VerifiedAllowed != nil {
		result.VerifiedAllowed = override.VerifiedAllowed
	}
	if override.PatternsAllowed != nil { // [] clears the defaults' patterns
		result.PatternsAllowed = override.PatternsAllowed
	}
	return &result
}

// mergeForkPRWorkflows merges by field.
func mergeForkPRWorkflows(base, override *ForkPRWorkflows) *ForkPRWorkflows {
	if base == nil {
		return override
	}
	if override == nil {
		return base
	}
	result := *base
	if override.RunWorkflowsFromForkPullRequests != nil {
		result.RunWorkflowsFromForkPullRequests = override.RunWorkflowsFromForkPullRequests
	}
	if override.SendWriteTokensToWorkflows != nil {
		result.SendWriteTokensToWorkflows = override.SendWriteTokensToWorkflows
	}
	if override.SendSecretsAndVariables != nil {
		result.SendSecretsAndVariables = override.SendSecretsAndVariables
	}
	if override.RequireApprovalForForkPRWorkflows != nil {
		result.RequireApprovalForForkPRWorkflows = override.RequireApprovalForForkPRWorkflows
	}
	return &result
}

// secretRef matches what a secret's value may refer to a variable with:
// ${name}, $name, and the $ forms a shell expands ($1, $$, ...). A ${ that
// does not start a complete ${name} matches alone.
var secretRef = regexp.MustCompile(`\$\{[^${}]*\}|\$\{|\$[A-Za-z_][A-Za-z0-9_]*|\$[0-9*#$@!?-]`)

// secretRefName returns the ENV_ variable that ref, a match of secretRef,
// refers to, or an error that says why the value cannot be used. Only
// ENV_-prefixed names are allowed, so that a manifest cannot pull arbitrary
// variables (e.g. GH_TOKEN) from the apply environment into a secret.
func secretRefName(ref string) (string, error) {
	name, braced := strings.CutPrefix(ref, "${")
	if braced {
		var closed bool
		if name, closed = strings.CutSuffix(name, "}"); !closed {
			return "", errors.New("has a ${ without its closing }: write a reference as ${ENV_NAME}")
		}
		if name == "" {
			return "", errors.New("has an empty ${}: write a reference as ${ENV_NAME}")
		}
	} else {
		name = ref[1:]
	}
	if strings.HasPrefix(name, "ENV_") {
		return name, nil
	}
	if !braced {
		// The text after a bare $ may be part of a literal secret.
		return "", errors.New("has a $ that does not refer to an ENV_ variable: only ${ENV_*} variables are allowed")
	}
	return "", fmt.Errorf("references ${%s}: only ${ENV_*} variables are allowed", name)
}

// expandSecretRefs replaces each reference in a secret's value with what
// lookup returns for its variable, which is not looked at for references
// again. If a reference cannot be replaced it returns the value as it is and
// an error for each such reference.
func expandSecretRefs(value string, lookup func(name string) (string, error)) (string, []error) {
	var errs []error
	expanded := secretRef.ReplaceAllStringFunc(value, func(ref string) string {
		name, err := secretRefName(ref)
		if err == nil {
			var v string
			if v, err = lookup(name); err == nil {
				return v
			}
		}
		errs = append(errs, err)
		return ref
	})
	if len(errs) > 0 {
		return value, errs
	}
	return expanded, nil
}

// CheckSecretRefs returns an error if a secret's value has a malformed
// reference or one to a variable without the ENV_ prefix. It does not look at
// the variables: validate and plan run where the secrets need not be set.
func CheckSecretRefs(repos []*Repository) error {
	_, err := expandSecrets(repos, func(string) (string, error) { return "", nil })
	return err
}

// ResolveSecrets expands ${ENV_*} references in secret values. It returns an
// error for what CheckSecretRefs does, or if a referenced ENV_* variable is
// unset or empty, rather than silently storing a corrupted value. A secret
// with an error keeps the value the manifest gives it.
func ResolveSecrets(repos []*Repository) error {
	specs, err := expandSecrets(repos, func(name string) (string, error) {
		v := os.Getenv(name)
		if v == "" {
			return "", fmt.Errorf("references ${%s}, which is unset or empty", name)
		}
		return v, nil
	})
	for i, repo := range repos {
		repo.Spec = specs[i]
	}
	return err
}

// expandSecrets returns the spec of each repository with the references in
// its secrets' values expanded. It leaves repos alone: the repositories of a
// RepositorySet share the slices they inherit from its defaults, so expanding
// in place would expand the variables' values again for the next repository.
func expandSecrets(repos []*Repository, lookup func(name string) (string, error)) ([]RepositorySpec, error) {
	var errs []error
	expand := func(repo *Repository, where string, secrets []Secret) []Secret {
		out := slices.Clone(secrets)
		for i, secret := range secrets {
			value, refErrs := expandSecretRefs(secret.Value, lookup)
			out[i].Value = value
			for _, err := range refErrs {
				errs = append(errs, fmt.Errorf("repo %s: %ssecret %q %w", repo.Metadata.Name, where, secret.Name, err))
			}
		}
		return out
	}
	specs := make([]RepositorySpec, len(repos))
	for i, repo := range repos {
		spec := repo.Spec
		spec.Secrets = expand(repo, "", spec.Secrets)
		spec.Environments = slices.Clone(spec.Environments)
		for j, env := range spec.Environments {
			spec.Environments[j].Secrets = expand(repo, fmt.Sprintf("environment %q: ", env.Name), env.Secrets)
		}
		specs[i] = spec
	}
	return specs, errors.Join(errs...)
}
