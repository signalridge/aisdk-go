package aisdk_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

var (
	mdLinkRe     = regexp.MustCompile(`\]\(([^)]+)\)`)
	htmlHrefRe   = regexp.MustCompile(`href="([^"]+)"`)
	goFenceRe    = regexp.MustCompile("(?s)```go\\n(.*?)\\n```")
	anyFenceRe   = regexp.MustCompile("(?s)```.*?```")
	inlineCodeRe = regexp.MustCompile("`[^`]*`")
	docLinkRe    = regexp.MustCompile(`\[([A-Z][A-Za-z0-9_]*(?:\.[A-Z][A-Za-z0-9_]*)?)\]`)
)

func githubHeadingSlug(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "#") {
		return "", false
	}
	trimmed = strings.TrimLeft(trimmed, "#")
	if trimmed == "" || (trimmed[0] != ' ' && trimmed[0] != '\t') {
		return "", false
	}
	title := strings.TrimSpace(trimmed)
	var b strings.Builder
	for _, r := range strings.ToLower(title) {
		switch {
		case unicode.IsLetter(r) || unicode.IsNumber(r) || r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return b.String(), true
}

func collectHeadingSlugs(markdown string) map[string]bool {
	slugs := make(map[string]bool)
	for _, line := range strings.Split(markdown, "\n") {
		if slug, ok := githubHeadingSlug(line); ok {
			slugs[slug] = true
		}
	}
	return slugs
}

func TestREADMELinksAndGoBlocks(t *testing.T) {
	exampleSrcBytes, err := os.ReadFile("example_test.go")
	if err != nil {
		t.Fatalf("read example_test.go: %v", err)
	}
	exampleNorm := normalizeCode(string(exampleSrcBytes))

	docs := []string{
		"README.md",
		"README.zh.md",
		"README.ja.md",
		"docs/structure.md",
		"docs/design.md",
		"docs/report.md",
	}

	for _, docPath := range docs {
		raw, err := os.ReadFile(docPath)
		if err != nil {
			t.Fatalf("read %s: %v", docPath, err)
		}
		content := string(raw)
		slugs := collectHeadingSlugs(content)
		baseDir := filepath.Dir(docPath)

		checkTarget := func(target string) {
			target = strings.TrimSpace(target)
			if target == "" ||
				strings.HasPrefix(target, "http://") ||
				strings.HasPrefix(target, "https://") ||
				strings.HasPrefix(target, "mailto:") {
				return
			}
			pathPart, frag, hasFrag := strings.Cut(target, "#")
			if pathPart == "" {
				if hasFrag && !slugs[frag] {
					t.Errorf("%s: broken anchor #%s (available: %v)", docPath, frag, keysOf(slugs))
				}
				return
			}
			resolved := filepath.Join(baseDir, filepath.FromSlash(pathPart))
			info, statErr := os.Stat(resolved)
			if statErr != nil {
				t.Errorf("%s: broken relative link %q (%v)", docPath, target, statErr)
				return
			}
			if hasFrag && !info.IsDir() && strings.HasSuffix(resolved, ".md") {
				otherRaw, readErr := os.ReadFile(resolved)
				if readErr != nil {
					t.Errorf("%s: read linked markdown %s: %v", docPath, resolved, readErr)
					return
				}
				otherSlugs := collectHeadingSlugs(string(otherRaw))
				if !otherSlugs[frag] {
					t.Errorf("%s: broken cross-file anchor %s#%s", docPath, pathPart, frag)
				}
			}
		}

		prose := inlineCodeRe.ReplaceAllString(anyFenceRe.ReplaceAllString(content, ""), "")
		for _, m := range mdLinkRe.FindAllStringSubmatch(prose, -1) {
			checkTarget(m[1])
		}
		for _, m := range htmlHrefRe.FindAllStringSubmatch(prose, -1) {
			checkTarget(m[1])
		}

		if strings.HasPrefix(docPath, "README") {
			blocks := goFenceRe.FindAllStringSubmatch(content, -1)
			if len(blocks) == 0 {
				t.Errorf("%s: expected at least one ```go code block", docPath)
			}
			for i, bm := range blocks {
				snippet := bm[1]
				verifySnippetParsesAndMatchesExample(t, docPath, i, snippet, exampleNorm)
			}
			if !strings.Contains(content, "Vercel AI SDK") ||
				!(strings.Contains(content, "## Acknowledgements") || strings.Contains(content, "## 致谢") || strings.Contains(content, "## 謝辞")) {
				t.Errorf("%s: missing Acknowledgements section stating Vercel AI SDK compatibility", docPath)
			}
		}
	}
	if _, err := os.Stat("THIRD_PARTY_LICENSES"); !os.IsNotExist(err) {
		t.Errorf("THIRD_PARTY_LICENSES must not exist when no third-party code is copied")
	}
}

func verifySnippetParsesAndMatchesExample(t *testing.T, docPath string, idx int, snippet, exampleNorm string) {
	t.Helper()
	fset := token.NewFileSet()
	parseSrc := snippet
	if !strings.HasPrefix(strings.TrimSpace(snippet), "package ") {
		parseSrc = "package p\nfunc _() {\n" + snippet + "\n}\n"
	}
	if _, err := parser.ParseFile(fset, docPath, parseSrc, 0); err != nil {
		t.Errorf("%s go block #%d failed Go syntax parse: %v", docPath, idx+1, err)
		return
	}

	body := snippet
	if strings.HasPrefix(strings.TrimSpace(snippet), "package ") {
		if _, after, ok := strings.Cut(snippet, "func main() {"); ok {
			if idxClose := strings.LastIndex(after, "}"); idxClose >= 0 {
				body = after[:idxClose]
			}
		}
	}
	normBody := normalizeCode(body)
	if !strings.Contains(exampleNorm, normBody) {
		t.Errorf("%s go block #%d is out of sync with example_test.go:\n%s", docPath, idx+1, normBody)
	}
}

func normalizeCode(s string) string {
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		line = strings.Join(strings.Fields(line), " ")
		if line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestGoDocLinksResolve(t *testing.T) {
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	exported := make(map[string]bool)
	methods := make(map[string]map[string]bool)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, parseErr := parser.ParseFile(fset, e.Name(), nil, parser.ParseComments)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", e.Name(), parseErr)
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if !d.Name.IsExported() {
					continue
				}
				if d.Recv == nil || len(d.Recv.List) == 0 {
					exported[d.Name.Name] = true
				} else if recv := receiverTypeName(d.Recv.List[0].Type); recv != "" {
					if methods[recv] == nil {
						methods[recv] = make(map[string]bool)
					}
					methods[recv][d.Name.Name] = true
				}
			case *ast.GenDecl:
				for _, sp := range d.Specs {
					switch s := sp.(type) {
					case *ast.TypeSpec:
						if s.Name.IsExported() {
							exported[s.Name.Name] = true
						}
					case *ast.ValueSpec:
						for _, n := range s.Names {
							if n.IsExported() {
								exported[n.Name] = true
							}
						}
					}
				}
			}
		}
	}

	docBytes, err := os.ReadFile("doc.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range docLinkRe.FindAllStringSubmatch(string(docBytes), -1) {
		ref := m[1]
		if typ, meth, hasDot := strings.Cut(ref, "."); hasDot {
			if !methods[typ][meth] {
				t.Errorf("doc.go: broken method doc link [%s]", ref)
			}
		} else if !exported[ref] {
			t.Errorf("doc.go: broken symbol doc link [%s]", ref)
		}
	}
}

func receiverTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return receiverTypeName(t.X)
	case *ast.IndexExpr:
		return receiverTypeName(t.X)
	case *ast.IndexListExpr:
		return receiverTypeName(t.X)
	case *ast.Ident:
		return t.Name
	default:
		return ""
	}
}
