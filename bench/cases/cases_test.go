package cases

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func caseRoot(t *testing.T, file, src string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "tests", "cases")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestReadKeepsNumberText(t *testing.T) {
	root := caseRoot(t, "op.json", `{"operation": "op", "cases": [{"a": 1.10, "b": "1.10"}, {"a": 2}]}`)
	got, _, err := Source{File: "op.json", Select: func(c map[string]any) bool { return c["b"] != nil }}.Read("p", root)
	if err != nil {
		t.Fatal(err)
	}
	if want := []map[string]any{{"a": json.Number("1.10"), "b": "1.10"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestReadOnlyGenerated(t *testing.T) {
	generated := []map[string]any{{"a": json.Number("2")}}
	got, _, err := Source{Generate: func() []map[string]any { return generated }}.Read("p", t.TempDir())
	if err != nil || !reflect.DeepEqual(got, generated) {
		t.Errorf("got %v, %v; want %v", got, err, generated)
	}
	if _, _, err := (Source{}).Read("p", t.TempDir()); err == nil || !strings.Contains(err.Error(), "no cases") {
		t.Errorf("no file and no Generate: %v", err)
	}
	if _, err := Of("no such part"); err == nil {
		t.Error("a part without a case source was found")
	}
}

func TestReadGivesTheFileEcho(t *testing.T) {
	root := caseRoot(t, "op.json", `{"operation": "op", "echo": ["at"], "cases": [{"a": 1}]}`)
	_, echo, err := Source{File: "op.json"}.Read("p", root)
	if err != nil || !reflect.DeepEqual(echo, []string{"at"}) {
		t.Errorf("echo %v, %v; want [at]", echo, err)
	}
}
