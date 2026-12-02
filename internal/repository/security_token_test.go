package repository

import (
	"context"
	"strings"
	"testing"

	"github.com/babarot/gh-infra/internal/manifest"
)

// GitHub answers 404 to the Dependabot alerts and security updates both when
// they are disabled and to a token that does not administer the repository
// (#348). A 404 is disabled only for a token that administers it: a user's
// with permissions.admin, or a GitHub App installation token with the
// Administration permission. For any other token plan fails and import
// leaves the setting unread.
func TestFetchDependabotSettings_Token(t *testing.T) {
	type setting struct {
		name string
		key  string
		spec manifest.Security
		got  func(CurrentSecurity) bool
		set  func(*fakeState, bool)
	}
	settings := []setting{
		{
			name: "vulnerability alerts", key: "security.vulnerability_alerts",
			spec: manifest.Security{VulnerabilityAlerts: manifest.Ptr(true)},
			got:  func(c CurrentSecurity) bool { return c.VulnerabilityAlerts },
			set:  func(s *fakeState, v bool) { s.VulnerabilityAlerts = v },
		},
		{
			name: "automated security fixes", key: "security.automated_security_fixes",
			spec: manifest.Security{AutomatedSecurityFixes: manifest.Ptr(true)},
			got:  func(c CurrentSecurity) bool { return c.AutomatedSecurityFixes },
			set:  func(s *fakeState, v bool) { s.AutomatedSecurityFixes = v },
		},
	}
	tokens := []struct {
		name  string
		token func(*fakeState)
		read  bool // whether a 404 is read as disabled
	}{
		{name: "admin", token: func(*fakeState) {}, read: true},
		{name: "installation token", token: func(s *fakeState) { s.AppToken = true }, read: true},
		{name: "token without access", token: func(s *fakeState) { s.NotAdmin = true }},
		{name: "installation token without access", token: func(s *fakeState) { s.AppToken, s.NotAdmin = true, true }},
	}
	for _, st := range settings {
		for _, tok := range tokens {
			for _, enabled := range []bool{false, true} {
				name := st.name + "/" + tok.name
				if enabled {
					name += "/enabled"
				} else {
					name += "/disabled"
				}
				state := func() fakeState {
					s := propEnvState()
					s.AutomatedSecurityFixes = false
					s.VulnerabilityAlerts = true // the security updates need the alerts
					st.set(&s, enabled)
					tok.token(&s)
					return s
				}
				t.Run(name+"/plan", func(t *testing.T) {
					spec := &manifest.Repository{Spec: manifest.RepositorySpec{Security: &st.spec}}
					current, err := NewProcessor(newFakeGitHub("o", "r", state()), nil).FetchRepository(context.Background(), "o", "r", spec, nil)
					if !tok.read {
						// Managing the security updates reads the alerts too
						// (ValidateDependencies), and the two are fetched at
						// once: either may fail first.
						if err == nil || !strings.Contains(err.Error(), "cannot read "+st.name) &&
							!strings.Contains(err.Error(), "cannot read vulnerability alerts") {
							t.Fatalf("err = %v, want one saying it cannot read %s", err, st.name)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					if got := st.got(current.Security); got != enabled {
						t.Errorf("%s = %v, want %v", st.name, got, enabled)
					}
				})
				t.Run(name+"/import", func(t *testing.T) {
					current, err := NewProcessor(newFakeGitHub("o", "r", state()), nil).FetchRepository(context.Background(), "o", "r", nil, nil)
					if err != nil {
						t.Fatal(err)
					}
					_, unread := current.Unread[st.key]
					if unread == tok.read {
						t.Errorf("%s unread = %v, want %v", st.key, unread, !tok.read)
					}
					if !tok.read {
						return
					}
					if got := st.got(current.Security); got != enabled {
						t.Errorf("%s = %v, want %v", st.name, got, enabled)
					}
				})
			}
		}
	}
}
