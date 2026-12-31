package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/babarot/gh-infra/internal/manifest"
)

// CurrentAutolink is an autolink reference as GitHub reports it.
type CurrentAutolink struct {
	ID             int
	KeyPrefix      string // as GitHub spells it
	URLTemplate    string
	IsAlphanumeric bool
}

func (p *Processor) fetchAutolinks(ctx context.Context, owner, name string, strict bool) (map[string]*CurrentAutolink, error) {
	autolinks, err := p.listAutolinks(ctx, owner+"/"+name)
	if err != nil {
		// As for labels: managed autolinks that cannot be read are an error,
		// and import leaves them unread.
		var parseErr autolinkParseError
		if !strict && (isIgnorableSubresourceError(err) || errors.As(err, &parseErr)) {
			return nil, unreadSetting(err)
		}
		return nil, fetchError(strict, "autolinks", owner, name, err)
	}
	result := make(map[string]*CurrentAutolink, len(autolinks))
	for _, a := range autolinks {
		result[a.KeyPrefix] = a
	}
	return result, nil
}

// listAutolinks reads the autolinks of repo. GitHub returns them all in one
// response: the endpoint has no pages.
func (p *Processor) listAutolinks(ctx context.Context, repo string) ([]*CurrentAutolink, error) {
	out, err := p.runner.Run(ctx, "api", "repos/"+repo+"/autolinks")
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID             int    `json:"id"`
		KeyPrefix      string `json:"key_prefix"`
		URLTemplate    string `json:"url_template"`
		IsAlphanumeric bool   `json:"is_alphanumeric"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, autolinkParseError{err}
	}
	autolinks := make([]*CurrentAutolink, 0, len(raw))
	for _, a := range raw {
		autolinks = append(autolinks, &CurrentAutolink{ID: a.ID, KeyPrefix: a.KeyPrefix, URLTemplate: a.URLTemplate, IsAlphanumeric: a.IsAlphanumeric})
	}
	return autolinks, nil
}

// autolinkParseError is a response listAutolinks could not parse.
type autolinkParseError struct{ err error }

func (e autolinkParseError) Error() string { return "parse response: " + e.err.Error() }
func (e autolinkParseError) Unwrap() error { return e.err }

// autolinkSummary is how the plan shows an autolink: its URL template, and
// that <num> matches digits only when it does.
func autolinkSummary(urlTemplate string, alphanumeric bool) string {
	if !alphanumeric {
		return urlTemplate + " (numeric)"
	}
	return urlTemplate
}

// diffAutolinks plans the autolinks: deletions first, then changes, then
// creates, which is the order apply needs, since GitHub refuses a prefix that
// overlaps one still there. Prefixes are matched without case, as GitHub
// does; a difference in case alone is a change.
func diffAutolinks(name string, desired *manifest.Repository, current *CurrentState) []Change {
	if !desired.Spec.ManagesAutolinks() {
		return nil
	}
	currentByKey := make(map[string]*CurrentAutolink, len(current.Autolinks))
	for _, a := range current.Autolinks {
		currentByKey[strings.ToLower(a.KeyPrefix)] = a
	}

	var deletes, updates, creates []Change
	declared := make(map[string]bool, len(desired.Spec.Autolinks))
	for _, d := range desired.Spec.Autolinks {
		key := strings.ToLower(d.KeyPrefix)
		declared[key] = true
		cur, ok := currentByKey[key]
		if !ok {
			creates = append(creates, Change{
				Type:     ChangeCreate,
				Resource: manifest.ResourceAutolink,
				Name:     name,
				Field:    d.KeyPrefix,
				NewValue: autolinkSummary(d.URLTemplate, d.IsAlphanumeric == nil || *d.IsAlphanumeric),
			})
			continue
		}
		var details []Change
		if d.KeyPrefix != cur.KeyPrefix {
			details = append(details, Change{Type: ChangeUpdate, Field: "key_prefix", OldValue: cur.KeyPrefix, NewValue: d.KeyPrefix})
		}
		if d.URLTemplate != cur.URLTemplate {
			details = append(details, Change{Type: ChangeUpdate, Field: "url_template", OldValue: cur.URLTemplate, NewValue: d.URLTemplate})
		}
		if d.IsAlphanumeric != nil && *d.IsAlphanumeric != cur.IsAlphanumeric {
			details = append(details, Change{Type: ChangeUpdate, Field: "is_alphanumeric", OldValue: cur.IsAlphanumeric, NewValue: *d.IsAlphanumeric})
		}
		if len(details) > 0 {
			updates = append(updates, Change{
				Type:     ChangeUpdate,
				Resource: manifest.ResourceAutolink,
				Name:     name,
				Field:    d.KeyPrefix,
				ObjectID: cur.ID,
				Details:  details,
			})
		}
	}

	if manifest.AutolinksReconcileMode(desired.Reconcile) == manifest.CollectionReconcileAuthoritative {
		for _, prefix := range slices.Sorted(maps.Keys(current.Autolinks)) {
			cur := current.Autolinks[prefix]
			if declared[strings.ToLower(prefix)] {
				continue
			}
			deletes = append(deletes, Change{
				Type:     ChangeDelete,
				Resource: manifest.ResourceAutolink,
				Name:     name,
				Field:    cur.KeyPrefix,
				OldValue: autolinkSummary(cur.URLTemplate, cur.IsAlphanumeric),
				ObjectID: cur.ID,
			})
		}
	}
	return slices.Concat(deletes, updates, creates)
}

// validateAutolinkOverlaps rejects a declared autolink that GitHub would
// refuse to create, since an autolink the plan keeps overlaps its prefix:
// one the manifest does not declare, under additive reconcile. One deleted
// by authoritative reconcile is deleted first, so it does not count.
func validateAutolinkOverlaps(desired *manifest.Repository, current *CurrentState) error {
	if !desired.Spec.ManagesAutolinks() || manifest.AutolinksReconcileMode(desired.Reconcile) == manifest.CollectionReconcileAuthoritative {
		return nil
	}
	declared := make(map[string]bool, len(desired.Spec.Autolinks))
	for _, d := range desired.Spec.Autolinks {
		declared[strings.ToLower(d.KeyPrefix)] = true
	}
	for _, prefix := range slices.Sorted(maps.Keys(current.Autolinks)) {
		if declared[strings.ToLower(prefix)] {
			continue
		}
		for _, d := range desired.Spec.Autolinks {
			if manifest.AutolinksOverlap(d.KeyPrefix, prefix) {
				return fmt.Errorf("autolinks: %q overlaps the autolink %q on GitHub, which the manifest does not declare, and GitHub refuses two prefixes where one starts with the other (declare %q, or use reconcile.autolinks: authoritative to delete it)", d.KeyPrefix, prefix, prefix)
			}
		}
	}
	return nil
}

// autolinkChangeNotes says that a changed autolink is deleted and created
// again: GitHub has no API to change one.
func autolinkChangeNotes(changes []Change) []string {
	var notes []string
	for _, c := range changes {
		if c.Resource == manifest.ResourceAutolink && c.Type == ChangeUpdate {
			notes = append(notes, fmt.Sprintf("autolink %q is changed by deleting it and creating it again, since GitHub cannot change one; if the create fails, it is missing until the next apply", c.Field))
		}
	}
	return notes
}

// applyAutolink applies a change to an autolink. A deletion and a change are
// for the autolink the plan read, by its ID: one created again since with the
// same prefix is not the one the plan shows. GitHub cannot change an autolink,
// so one with that ID is as the plan read it. A change creates it again with
// what the manifest declares and, for what it leaves out, the autolink's
// current value.
func (p *Processor) applyAutolink(ctx context.Context, c Change, repo *manifest.Repository) error {
	fullName := repo.Metadata.FullName()
	errField := "autolink:" + c.Field

	var declared *manifest.Autolink
	for i := range repo.Spec.Autolinks {
		if strings.EqualFold(repo.Spec.Autolinks[i].KeyPrefix, c.Field) {
			declared = &repo.Spec.Autolinks[i]
			break
		}
	}
	if c.Type != ChangeDelete && declared == nil {
		return fmt.Errorf("autolink %q not found in desired state", c.Field)
	}

	alphanumeric := true
	if c.Type != ChangeCreate {
		if c.ObjectID == 0 {
			return fmt.Errorf("autolink %q %s change is missing the autolink ID", c.Field, c.Type)
		}
		autolinks, err := p.listAutolinks(ctx, fullName)
		if err != nil {
			return wrapError(fmt.Errorf("read the autolinks: %w", err), fullName, errField)
		}
		i := slices.IndexFunc(autolinks, func(a *CurrentAutolink) bool { return a.ID == c.ObjectID })
		if i < 0 {
			return fmt.Errorf("autolink %q (ID %d) is no longer on GitHub: it was deleted or created again after the plan read it; run plan again", c.Field, c.ObjectID)
		}
		_, err = p.runner.RunOnce(ctx, nil, "api", fmt.Sprintf("repos/%s/autolinks/%d", fullName, c.ObjectID), "--method", "DELETE")
		if err != nil || c.Type == ChangeDelete {
			return wrapError(err, fullName, errField)
		}
		alphanumeric = autolinks[i].IsAlphanumeric
	}

	payload := map[string]any{"key_prefix": declared.KeyPrefix, "url_template": declared.URLTemplate}
	switch {
	case declared.IsAlphanumeric != nil:
		payload["is_alphanumeric"] = *declared.IsAlphanumeric
	case c.Type == ChangeUpdate:
		// Left out, it keeps the value it had, not GitHub's default.
		payload["is_alphanumeric"] = alphanumeric
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal autolink payload: %w", err)
	}
	_, err = p.runner.RunOnce(ctx, body,
		"api", "repos/"+fullName+"/autolinks",
		"--method", "POST",
		"--header", "Accept: application/vnd.github+json",
		"--input", "-",
	)
	return wrapError(err, fullName, errField)
}
