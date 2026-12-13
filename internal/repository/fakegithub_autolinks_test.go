package repository

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/babarot/gh-infra/internal/gh"
)

// fakeAutolink is an autolink reference in the shape of the REST API.
type fakeAutolink struct {
	ID             int    `json:"id"`
	KeyPrefix      string `json:"key_prefix"`
	URLTemplate    string `json:"url_template"`
	IsAlphanumeric bool   `json:"is_alphanumeric"`
}

// fakeAutolinkPrefix is what GitHub accepts as a prefix (seen 2026-12).
var fakeAutolinkPrefix = regexp.MustCompile(`^[A-Za-z0-9.\-_+=:/#]{1,32}$`)

// apiAutolinks answers repos/{owner}/{repo}/autolinks. GitHub has no API to
// change an autolink. A create fails with 422, as GitHub's did (2026-12),
// when the prefix has other characters or more than 32, when the URL is not
// absolute or has no <num>, and when the prefix is an existing one or one
// starts with the other, all compared without case. is_alphanumeric is true
// when left out.
func (f *fakeGitHub) apiAutolinks(sub, method string, body []byte) ([]byte, bool, error) {
	switch {
	case sub == "" && method == "GET":
		return mustJSON(append([]fakeAutolink{}, f.s.Autolinks...)), false, nil
	case sub == "" && method == "POST":
		var p map[string]any
		if err := json.Unmarshal(body, &p); err != nil {
			return nil, false, errUnknown
		}
		a := fakeAutolink{IsAlphanumeric: true}
		for k, v := range p {
			switch k {
			case "key_prefix", "url_template":
				s, ok := v.(string)
				if !ok {
					return nil, false, fakeStatus(gh.ErrValidation, k+" is not a string")
				}
				if k == "key_prefix" {
					a.KeyPrefix = s
				} else {
					a.URLTemplate = s
				}
			case "is_alphanumeric":
				b, ok := v.(bool)
				if !ok {
					return nil, false, fakeStatus(gh.ErrValidation, k+" is not a boolean")
				}
				a.IsAlphanumeric = b
			default:
				return nil, false, errUnknown
			}
		}
		if !fakeAutolinkPrefix.MatchString(a.KeyPrefix) {
			return nil, false, fakeStatus(gh.ErrValidation, "key_prefix must only contain letters, numbers, or .-_+=:/#")
		}
		if !strings.Contains(a.URLTemplate, "<num>") {
			return nil, false, fakeStatus(gh.ErrValidation, "url_template is missing a <num> token")
		}
		if u, err := url.Parse(a.URLTemplate); err != nil || u.Scheme == "" || u.Host == "" {
			return nil, false, fakeStatus(gh.ErrValidation, "url_template must be an absolute URL")
		}
		for _, e := range f.s.Autolinks {
			n, o := strings.ToLower(a.KeyPrefix), strings.ToLower(e.KeyPrefix)
			if n == o {
				return nil, false, fakeStatus(gh.ErrValidation, "key_prefix already_exists")
			}
			if strings.HasPrefix(n, o) || strings.HasPrefix(o, n) {
				return nil, false, fakeStatus(gh.ErrValidation, "The new prefix overlaps the existing prefix "+strconv.Quote(e.KeyPrefix))
			}
		}
		f.s.NextAutolinkID++
		a.ID = f.s.NextAutolinkID
		f.s.Autolinks = append(f.s.Autolinks, a)
		return mustJSON(a), true, nil
	case sub != "" && method == "DELETE":
		id, err := strconv.Atoi(sub)
		if err != nil {
			return nil, false, errUnknown
		}
		i := slices.IndexFunc(f.s.Autolinks, func(a fakeAutolink) bool { return a.ID == id })
		if i < 0 {
			return nil, false, fakeStatus(gh.ErrNotFound, "Not Found")
		}
		f.s.Autolinks = slices.Delete(f.s.Autolinks, i, i+1)
		return nil, true, nil
	}
	return nil, false, errUnknown
}
