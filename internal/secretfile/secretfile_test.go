package secretfile

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestFormatPathsAndMerge(t *testing.T) {
	got, err := Parse("\ufeff# c\r\nA=1\rB = two words # note\nC=\"q # kept\" # tail\nD='s'\n\nE=\n", "f")
	want := map[string]string{"A": "1", "B": "two words", "C": "q # kept", "D": "s", "E": ""}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse = %v, %v; want %v", got, err, want)
	}
	for _, bad := range []string{"export A=1", "A=\"open", "just words", "A=\"x\" y"} {
		_, err := Parse("ok=1\n"+bad+"\n", "f")
		if err == nil || !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), bad) {
			t.Errorf("%q: error %v should name line 2 and not show the line", bad, err)
		}
	}

	paths := Paths(`%LocalAppData%\app\a.env; ;~/b.env;%NOPE%\c`, []string{`LOCALAPPDATA=C:\L`}, "/home/x")
	if want := []string{`C:\L\app\a.env`, "/home/x/b.env", `%NOPE%\c`}; !reflect.DeepEqual(paths, want) {
		t.Errorf("Paths = %q, want %q", paths, want)
	}

	dir := t.TempDir()
	first, second := filepath.Join(dir, "1.env"), filepath.Join(dir, "2.env")
	os.WriteFile(first, []byte("K=old\nONLY=1\n"), 0o600)
	os.WriteFile(second, []byte("K=new\n"), 0o600)
	merged, err := Load([]string{first, filepath.Join(dir, "missing.env"), second})
	if err != nil || merged["K"] != "new" || merged["ONLY"] != "1" {
		t.Errorf("Load = %v, %v; want the later file to win and a missing file to add nothing", merged, err)
	}
}
