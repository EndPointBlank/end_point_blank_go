package endpointblank

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// readmeExampleFiles hold every README Go snippet inside a function, so the
// compiler checks them.
var readmeExampleFiles = []string{"readme_example_test.go", "readme_example_go123_test.go"}

// readmeSnippetSkipped says why a README snippet is not compiled, or "".
func readmeSnippetSkipped(snippet string) string {
	switch {
	case strings.HasPrefix(strings.TrimSpace(snippet), "import "):
		return "an import list; the example files import the same paths"
	case strings.Contains(snippet, "chi."), strings.Contains(snippet, "gin."):
		return "needs a third-party router; the module depends only on the standard library"
	}
	return ""
}

// normalizeGo drops indentation and blank lines, so a snippet matches its
// copy nested inside a function.
func normalizeGo(src string) string {
	var lines []string
	for _, line := range strings.Split(src, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// Every Go snippet in the README must appear verbatim in an example file,
// where it is compiled, so the documentation cannot drift from the API (S6).
// A full program is matched from its func main on (its imports are the
// example file's).
func TestREADMEGoSnippetsAreCompiled(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	var examples strings.Builder
	for _, name := range readmeExampleFiles {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		examples.WriteString(normalizeGo(string(src)) + "\n")
	}
	compiled := examples.String()

	blocks := regexp.MustCompile("(?s)```go\n(.*?)```").FindAllStringSubmatchIndex(string(readme), -1)
	if len(blocks) < 20 {
		t.Fatalf("found only %d Go snippets in the README", len(blocks))
	}
	checked := 0
	for _, b := range blocks {
		snippet := string(readme[b[2]:b[3]])
		line := strings.Count(string(readme[:b[0]]), "\n") + 1
		if why := readmeSnippetSkipped(snippet); why != "" {
			t.Logf("README.md:%d not compiled: %s", line, why)
			continue
		}
		if strings.HasPrefix(snippet, "package main") {
			i := strings.Index(snippet, "func main()")
			if i < 0 {
				t.Errorf("README.md:%d: a program without func main", line)
				continue
			}
			snippet = snippet[i:]
		}
		if !strings.Contains(compiled, normalizeGo(snippet)) {
			t.Errorf("README.md:%d: this snippet is not in %v, so it is not compiled:\n%s",
				line, readmeExampleFiles, snippet)
		}
		checked++
	}
	t.Logf("%d README snippets compiled", checked)
}
