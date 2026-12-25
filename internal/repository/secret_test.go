package repository

import (
	"bytes"
	"context"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joho/godotenv"

	"github.com/babarot/gh-infra/internal/gh"
	"github.com/babarot/gh-infra/internal/logger"
	"github.com/babarot/gh-infra/internal/manifest"
)

func TestSetSecret(t *testing.T) {
	plain := func(name string) []string { return []string{"secret", "set", name, "--repo", "o/r"} }
	envFile := []string{"secret", "set", "--repo", "o/r", "--env-file", "-"}
	for _, tt := range []struct {
		name, secret, env, value string
		version                  string // of gh; asked only for a value that ends in a newline
		want                     []string
		wantStdin                string
		wantErr                  string
	}{
		{name: "a value is stdin as it is", secret: "TOKEN", value: "a\n\"$b\"", want: plain("TOKEN"), wantStdin: "a\n\"$b\""},
		{name: "an empty value", secret: "TOKEN", want: plain("TOKEN")},
		{name: "of an environment", secret: "TOKEN", env: "prod", value: "v",
			want: append(plain("TOKEN"), "--env", "prod"), wantStdin: "v"},
		{name: "a newline at the end is kept", secret: "KEY_1", value: "a\n", version: "2.103.3 (2026-10-26)",
			want: envFile, wantStdin: `KEY_1="a\n"`},
		{name: "a newline at the end, of an environment", secret: "KEY", env: "prod", value: "a\r", version: "2.23.0 (2023-02-08)",
			want: []string{"secret", "set", "--repo", "o/r", "--env", "prod", "--env-file", "-"}, wantStdin: `KEY="a\r"`},
		{name: "a gh too old to keep the newline", secret: "KEY", value: "s3cret\n", version: "2.22.1 (2023-01-28)",
			wantErr: "gh 2.23.0 or later"},
		{name: "a distribution's old gh", secret: "KEY", value: "s3cret\n", version: "2.4.0+dfsg1 (2022-03-23)",
			wantErr: "gh 2.23.0 or later"},
		{name: "gh 1", secret: "KEY", value: "s3cret\n", version: "1.14.0 (2021-08-04)", wantErr: "gh 2.23.0 or later"},
		{name: "a distribution's gh", secret: "KEY", value: "a\n", version: "2.46.0+dfsg1 (2024-03-20)",
			want: envFile, wantStdin: `KEY="a\n"`},
		{name: "a gh 3", secret: "KEY", value: "a\n", version: "3.0.0 (2030-01-01)", want: envFile, wantStdin: `KEY="a\n"`},
		{name: "a gh built without a version", secret: "KEY", value: "a\n", version: "DEV", want: envFile, wantStdin: `KEY="a\n"`},
		// The dotenv parser prints the whole line, the value with it, when
		// it does not accept the name. GitHub refuses these names.
		{name: "a name with a hyphen", secret: "MY-KEY", value: "a\n", want: plain("MY-KEY"), wantStdin: "a\n"},
		{name: "a name that is not ASCII", secret: "鍵", value: "a\n", want: plain("鍵"), wantStdin: "a\n"},
		// gh would read -f- as --env-file -, and print the value it cannot
		// parse in its error.
		{name: "a name gh takes for a flag", secret: "-f-", value: "s3cret", wantErr: "starts with a hyphen"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mock := &gh.MockRunner{Responses: map[string][]byte{
				"version": []byte("gh version " + tt.version + "\nhttps://github.com/cli/cli/releases/tag/v9.9.9\n"),
			}}
			err := NewProcessor(mock, nil).setSecret(context.Background(), "o/r", tt.env, tt.secret, tt.value)

			calls, stdin := mock.Called, mock.CalledStdin
			if tt.version != "" {
				if len(calls) == 0 || !slices.Equal(calls[0], []string{"version"}) {
					t.Fatalf("calls = %q, want gh version first", calls)
				}
				calls, stdin = calls[1:], stdin[1:]
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) || strings.Contains(err.Error(), "s3cret") {
					t.Errorf("err = %v, want %q without the value", err, tt.wantErr)
				}
				if len(calls) != 0 {
					t.Errorf("calls = %q, want none after the version", calls)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(calls) != 1 || !slices.Equal(calls[0], tt.want) {
				t.Fatalf("calls = %q, want %q", calls, tt.want)
			}
			if stdin[0] == nil || string(stdin[0]) != tt.wantStdin {
				t.Errorf("stdin = %q, want %q", stdin[0], tt.wantStdin)
			}
		})
	}
}

// gh reads --env-file with godotenv. go.mod holds the version gh uses, so
// that this compares with what gh does and not with our own reading of it.
func TestDotenvLineReadsBack(t *testing.T) {
	parts := []string{`\`, `"`, `'`, "$", "\n", "\r", "n", "r", "#", " ", "{", "}", "(", ")", "=", ":", "`", "A", "HOME", "é", "\t", "\xff", "\xa0", "\x00"}
	r := rand.New(rand.NewPCG(1, 2))
	for range 20000 {
		var b strings.Builder
		for range r.IntN(9) {
			b.WriteString(parts[r.IntN(len(parts))])
		}
		value := b.String() + []string{"\n", "\r"}[r.IntN(2)]
		got, err := godotenv.UnmarshalBytes(dotenvLine("KEY", value))
		if err != nil || len(got) != 1 || got["KEY"] != value {
			t.Fatalf("%q reads back as %q (%v)", value, got, err)
		}
	}
}

// The retry of a 404 from a new repository logs the command.
func TestNewRepositoryRunnerLogsNoValue(t *testing.T) {
	var buf bytes.Buffer
	level := logger.Default.GetLevel()
	logger.Init("trace")
	logger.Default.SetOutput(&buf)
	t.Cleanup(func() {
		logger.Default.SetOutput(os.Stderr)
		logger.Default.SetLevel(level)
	})
	r := newRepositoryRunner{Runner: &notFoundRunner{failures: 1}, sleep: func(context.Context, time.Duration) error { return nil }}
	if _, err := r.Run(context.Background(), "variable", "set", "REGION", "--repo", "o/r", "--body", "s3cret"); err != nil {
		t.Fatal(err)
	}
	if out := buf.String(); !strings.Contains(out, "variable set REGION") || strings.Contains(out, "s3cret") {
		t.Errorf("log = %q, want the command without the value", out)
	}
}

// A variable keeps --body: plan compares its value, and gh would drop a
// newline at its end from stdin.
func TestApplyVariableKeepsTheNewline(t *testing.T) {
	repo := &manifest.Repository{
		Metadata: manifest.RepositoryMetadata{Owner: "o", Name: "r"},
		Spec:     manifest.RepositorySpec{Variables: []manifest.Variable{{Name: "MOTD", Value: "hello\n"}}},
	}
	checkApplyProperties(t, propState(), repo, false)
}
