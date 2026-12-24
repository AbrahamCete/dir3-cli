package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AbrahamCete/dir3-cli/internal/dir3"
)

func readRepoFile(t *testing.T, parts ...string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

// workflowStep returns the body of a named step, or "" when it is absent.
func workflowStep(workflow, name string) string {
	_, rest, _ := strings.Cut(workflow, "- name: "+name+"\n")
	body, _, _ := strings.Cut(rest, "\n\n")
	return strings.TrimSpace(body)
}

func TestReleaseVerifiesWhatCIVerifies(t *testing.T) {
	ci := readRepoFile(t, ".github", "workflows", "ci.yml")
	release := readRepoFile(t, ".github", "workflows", "release.yml")
	verify, publish, ok := strings.Cut(release, "\n  release:\n")
	if !ok || !strings.Contains(publish, "needs: verify") {
		t.Fatal("release job must depend on a separate verify job")
	}
	for _, step := range []string{"Test with race detector", "Compile Windows test binaries for all packages", "Cross-compile all release targets"} {
		if want := workflowStep(ci, step); want == "" || workflowStep(verify, step) != want {
			t.Errorf("verify job must run the CI step %q", step)
		}
	}
	for _, workflow := range []string{ci, release} {
		for _, line := range strings.Split(workflow, "\n") {
			_, ref, uses := strings.Cut(line, "uses: ")
			if !uses {
				continue
			}
			_, sha, _ := strings.Cut(strings.Fields(ref)[0], "@")
			if len(sha) != 40 {
				t.Errorf("action is not pinned to a commit: %s", ref)
			}
		}
	}
}

func TestModuleAndDocs(t *testing.T) {
	mod := readRepoFile(t, "go.mod")
	if strings.Contains(mod, "require") || !strings.Contains(mod, "\ngo 1.24\n") {
		t.Errorf("go.mod = %s", mod)
	}
	doc := readRepoFile(t, "docs", "reforma-digital-README.md")
	if n := strings.Count(doc, "\n"); n < 45 || n > 58 {
		t.Errorf("Spanish document has %d lines, want 45 to 58", n)
	}
	for name, body := range map[string]string{"Spanish document": doc, "README": readRepoFile(t, "README.md")} {
		if !strings.Contains(body, dir3.LicenseURL) || !strings.Contains(body, dir3.AttributionText) {
			t.Errorf("%s lacks the PAE attribution", name)
		}
	}
}
