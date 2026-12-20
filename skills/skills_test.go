package skills

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// skillDirs returns the skill directories on disk, to check that the embed
// pattern takes every one of them.
func skillDirs(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(e.Name(), "SKILL.md")); err == nil {
			dirs = append(dirs, e.Name())
		}
	}
	return dirs
}

func TestList_EmbedsEverySkillAndReference(t *testing.T) {
	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range list {
		got = append(got, s.Name)
		if s.Description == "" {
			t.Errorf("%s: empty description", s.Name)
		}
		files, err := filepath.Glob(filepath.Join(s.Name, "references", "*.md"))
		if err != nil {
			t.Fatal(err)
		}
		var want []string
		for _, f := range files {
			want = append(want, strings.TrimSuffix(filepath.Base(f), ".md"))
		}
		if !slices.Equal(s.References, want) {
			t.Errorf("%s: references = %v, files on disk = %v", s.Name, s.References, want)
		}
	}
	if want := skillDirs(t); !slices.Equal(got, want) {
		t.Errorf("skills = %v, directories on disk = %v", got, want)
	}
}

func TestRead_ReturnsTheFilesUnchanged(t *testing.T) {
	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		got, err := s.Read()
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(filepath.Join(s.Name, "SKILL.md"))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Errorf("%s/SKILL.md differs from the file", s.Name)
		}
		for _, r := range s.References {
			got, err := s.ReadReference(r)
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(filepath.Join(s.Name, "references", r+".md"))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(want) {
				t.Errorf("%s/references/%s.md differs from the file", s.Name, r)
			}
		}
	}
}

var relativeLink = regexp.MustCompile(`\]\(([^)#:]+)`)

// The links in a SKILL.md are what an agent passes to "gh infra skill <name>
// <reference>", so each must name an embedded reference. A link outside the
// skill's directory cannot be followed from the printed text.
func TestSkillLinks_NameEmbeddedReferences(t *testing.T) {
	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		body, err := s.Read()
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range relativeLink.FindAllStringSubmatch(string(body), -1) {
			if !strings.HasPrefix(m[1], "./references/") {
				t.Errorf("%s/SKILL.md links to %s, outside its references", s.Name, m[1])
				continue
			}
			if _, err := s.ReadReference(m[1]); err != nil {
				t.Errorf("%s/SKILL.md links to %s: %v", s.Name, m[1], err)
			}
		}
	}
}

// A reference links to the other references of its skill as "./<name>.md".
func TestReferenceLinks_NameEmbeddedReferences(t *testing.T) {
	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		for _, r := range s.References {
			body, err := s.ReadReference(r)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range relativeLink.FindAllStringSubmatch(string(body), -1) {
				link := m[1]
				if !strings.HasPrefix(link, "./") || strings.Contains(link[2:], "/") {
					t.Errorf("%s/references/%s.md links to %s, outside its references", s.Name, r, link)
					continue
				}
				if _, err := s.ReadReference(link); err != nil {
					t.Errorf("%s/references/%s.md links to %s: %v", s.Name, r, link, err)
				}
			}
		}
	}
}

func TestReadReference_AcceptsTheFormsOfALink(t *testing.T) {
	s, err := Get("repository-manifest")
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"labels", "labels.md", "references/labels.md", "./references/labels.md"} {
		if _, err := s.ReadReference(ref); err != nil {
			t.Errorf("ReadReference(%q): %v", ref, err)
		}
	}
}

func TestGet_RejectsUnknownNames(t *testing.T) {
	for _, name := range []string{"", "nope", ".", "..", "../skills", "gh-infra/references"} {
		if _, err := Get(name); err == nil || !strings.Contains(err.Error(), "available: ci-cd") {
			t.Errorf("Get(%q) = %v, want an error listing the skills", name, err)
		}
	}
	s, err := Get("gh-infra")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadReference("../SKILL"); err == nil {
		t.Error("ReadReference(../SKILL) did not fail")
	}
}
