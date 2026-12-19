package cmd

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestSchemaCmd_PrintsTheSchema(t *testing.T) {
	cmd := newSchemaCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(nil)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		t.Fatalf("output is not JSON: %v", err)
	}
	if s["$schema"] != "http://json-schema.org/draft-07/schema#" {
		t.Errorf("$schema = %v", s["$schema"])
	}
}

func TestSchemaCmd_TakesNoArgs(t *testing.T) {
	cmd := newSchemaCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"repos/"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected an error for an argument")
	}
}
