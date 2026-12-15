package job

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPartsSource(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "sample.go"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("committed version")
	git("add", "sample.go")
	git("-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture")
	write("working version")
	for _, test := range []struct {
		source Source
		want   string
	}{
		{Source{}, "working version"},
		{Source{Type: "git", Ref: "HEAD"}, "committed version"},
	} {
		parts, err := Parts(context.Background(), "Review", root, []string{"sample.go"}, nil, test.source)
		if err != nil {
			t.Fatal(err)
		}
		text, err := Text(parts)
		if err != nil || !strings.Contains(text, test.want) {
			t.Fatalf("source %v: %q, %v", test.source, text, err)
		}
		if test.source.Type == "git" && !strings.Contains(text, `"commit":`) {
			t.Fatal("missing commit provenance")
		}
	}
	if _, err := Parts(context.Background(), "Review", root, []string{"sample.go"}, nil, Source{Type: "git", Ref: "missing-ref"}); err == nil {
		t.Fatal("missing revision should fail")
	}
}
