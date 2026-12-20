// Package skills holds the agent skills of this directory, embedded in the
// binary so that `gh infra skill` prints the ones that match this version.
// The Markdown files are the only copy: the command prints them unchanged.
package skills

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"

	"github.com/babarot/go-yaml/v2"
)

//go:embed */SKILL.md */references/*.md
var files embed.FS

// Skill is one skill directory: its SKILL.md and its references.
type Skill struct {
	Name        string
	Description string
	// References are the file names under references/, without ".md".
	References []string
}

// List returns every embedded skill, sorted by name.
func List() ([]Skill, error) {
	dirs, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, err
	}
	var skills []Skill
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		s, err := load(d.Name())
		if err != nil {
			return nil, err
		}
		skills = append(skills, s)
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	return skills, nil
}

// Get returns the skill with this name.
func Get(name string) (Skill, error) {
	if !validName(name) {
		return Skill{}, notFound("skill", name, names(), "")
	}
	if _, err := fs.Stat(files, path.Join(name, "SKILL.md")); err != nil {
		return Skill{}, notFound("skill", name, names(), "")
	}
	return load(name)
}

// Read returns the SKILL.md of the skill, as it is in the repository.
func (s Skill) Read() ([]byte, error) {
	return files.ReadFile(path.Join(s.Name, "SKILL.md"))
}

// ReadReference returns a reference of the skill. ref is the file name with
// or without ".md", and may start with "references/" or "./references/", as
// the links in SKILL.md do.
func (s Skill) ReadReference(ref string) ([]byte, error) {
	name := strings.TrimPrefix(ref, "./")
	name = strings.TrimPrefix(name, "references/")
	name = strings.TrimSuffix(name, ".md")
	for _, r := range s.References {
		if r == name {
			return files.ReadFile(path.Join(s.Name, "references", r+".md"))
		}
	}
	return nil, notFound("reference", ref, s.References, " of skill "+s.Name)
}

func load(name string) (Skill, error) {
	body, err := files.ReadFile(path.Join(name, "SKILL.md"))
	if err != nil {
		return Skill{}, err
	}
	desc, err := description(body)
	if err != nil {
		return Skill{}, fmt.Errorf("skill %s: %w", name, err)
	}
	s := Skill{Name: name, Description: desc}
	refs, err := fs.ReadDir(files, path.Join(name, "references"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Skill{}, err
	}
	for _, r := range refs {
		s.References = append(s.References, strings.TrimSuffix(r.Name(), ".md"))
	}
	sort.Strings(s.References)
	return s, nil
}

// description reads the description from the YAML front matter of a SKILL.md.
func description(body []byte) (string, error) {
	rest, ok := bytes.CutPrefix(body, []byte("---\n"))
	if !ok {
		return "", fmt.Errorf("no front matter")
	}
	front, _, ok := bytes.Cut(rest, []byte("\n---\n"))
	if !ok {
		return "", fmt.Errorf("front matter is not closed")
	}
	var meta struct {
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal(front, &meta); err != nil {
		return "", err
	}
	return strings.TrimSpace(meta.Description), nil
}

func validName(name string) bool {
	return name != "" && !strings.ContainsAny(name, `/\`) && name != "." && name != ".."
}

func names() []string {
	skills, err := List()
	if err != nil {
		return nil
	}
	out := make([]string, len(skills))
	for i, s := range skills {
		out[i] = s.Name
	}
	return out
}

func notFound(what, name string, choices []string, of string) error {
	return fmt.Errorf("unknown %s %q%s (available: %s)", what, name, of, strings.Join(choices, ", "))
}
