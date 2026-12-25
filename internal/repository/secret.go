package repository

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// setSecret sets a secret of the repository, or of its environment envName
// when that is not empty. The value goes to gh on stdin, never in the
// arguments, which other users can read (ps) and which are logged.
//
// gh drops the newlines at the end of a value it reads from stdin, and a
// private key without its last newline may not load. Such a value is sent as
// a dotenv line instead, the only other form gh reads from stdin.
func (p *Processor) setSecret(ctx context.Context, fullName, envName, name, value string) error {
	// gh would take the name for a flag. With -f- it reads the value as a
	// dotenv file and prints it in its error.
	if strings.HasPrefix(name, "-") {
		return fmt.Errorf("the name of the secret starts with a hyphen, which GitHub does not accept")
	}
	target := []string{"--repo", fullName}
	if envName != "" {
		target = append(target, "--env", envName)
	}
	if !strings.HasSuffix(value, "\n") && !strings.HasSuffix(value, "\r") || !dotenvName.MatchString(name) {
		_, err := p.runner.RunWithStdin(ctx, []byte(value), append([]string{"secret", "set", name}, target...)...)
		return err
	}
	if err := p.checkDotenvSupport(ctx); err != nil {
		return err
	}
	args := append([]string{"secret", "set"}, target...)
	_, err := p.runner.RunWithStdin(ctx, dotenvLine(name, value), append(args, "--env-file", "-")...)
	return err
}

// dotenvName matches the names a dotenv line may have. For any other name
// gh's parser prints the whole line, the value with it, in its error. GitHub
// refuses those names, so nothing is lost by sending them the plain way.
var dotenvName = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

var dotenvEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "\n", `\n`, "\r", `\r`)

// dotenvLine returns name="value" as gh's dotenv parser reads it back. Only
// for a value that ends in a newline: the parser drops a quote at the end of
// a quoted value.
func dotenvLine(name, value string) []byte {
	return []byte(name + `="` + dotenvEscaper.Replace(value) + `"`)
}

var ghVersion = regexp.MustCompile(`^gh version (\d+)\.(\d+)\.(\d+)`)

// checkDotenvSupport fails for a gh before 2.23.0. Its dotenv parser takes a
// # inside quotes for a comment and can drop a part of the value without an
// error. A gh built without a version number is taken as new enough.
func (p *Processor) checkDotenvSupport(ctx context.Context) error {
	out, err := p.runner.Run(ctx, "version")
	if err != nil {
		return fmt.Errorf("read the version of gh: %w", err)
	}
	m := ghVersion.FindStringSubmatch(string(out))
	if m == nil {
		return nil
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major < 2 || major == 2 && minor < 23 {
		return fmt.Errorf("a secret whose value ends in a newline needs gh 2.23.0 or later, and this is gh %s.%s.%s: update gh", m[1], m[2], m[3])
	}
	return nil
}
