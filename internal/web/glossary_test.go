package web_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

type glossaryFile struct {
	Terms []glossaryTerm `json:"terms"`
}

type glossaryTerm struct {
	ID     string   `json:"id"`
	Title  string   `json:"title"`
	Match  []string `json:"match"`
	Prefix bool     `json:"prefix"`
	Text   string   `json:"text"`
}

func loadGlossary(t *testing.T) glossaryFile {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("static", "glossary.json"))
	if err != nil {
		t.Fatalf("read glossary: %v", err)
	}
	var file glossaryFile
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("parse glossary: %v", err)
	}
	return file
}

func TestGlossaryEntriesAreCompleteAndUnique(t *testing.T) {
	t.Parallel()

	file := loadGlossary(t)
	if len(file.Terms) == 0 {
		t.Fatal("glossary has no terms")
	}
	ids := make(map[string]bool, len(file.Terms))
	for _, term := range file.Terms {
		if strings.TrimSpace(term.ID) == "" {
			t.Error("glossary entry has an empty id")
			continue
		}
		if ids[term.ID] {
			t.Errorf("duplicate glossary id %q", term.ID)
		}
		ids[term.ID] = true
		if strings.TrimSpace(term.Title) == "" {
			t.Errorf("glossary %q has an empty title", term.ID)
		}
		if strings.TrimSpace(term.Text) == "" {
			t.Errorf("glossary %q has empty text", term.ID)
		}
		for _, match := range term.Match {
			if match != strings.ToLower(match) {
				t.Errorf("glossary %q match %q is not lower case", term.ID, match)
			}
		}
	}
}

func TestEveryReasonCodeHasAGlossaryEntry(t *testing.T) {
	t.Parallel()

	file := loadGlossary(t)
	known := make(map[string]bool)
	for _, term := range file.Terms {
		for _, match := range term.Match {
			known[match] = true
		}
	}

	codes := make(map[string]bool)
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "CLASSIFIER.md"))
	if err != nil {
		t.Fatalf("read classifier doc: %v", err)
	}
	text := string(doc)
	start := strings.Index(text, "## 3. Transport error classes")
	end := strings.Index(text, "## 4. Response normalization")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("could not find the transport tables in docs/CLASSIFIER.md")
	}
	docCode := regexp.MustCompile("`((?:dns|doh|dot|tcp|tls|http|icmp|ntp|quic|pmtu|policy|trace)_[a-z0-9_]+)`")
	for _, match := range docCode.FindAllStringSubmatch(text[start:end], -1) {
		codes[match[1]] = true
	}

	codeLiteral := regexp.MustCompile(`"(?:dns|doh|dot|tcp|tls|http|icmp|ntp|quic|pmtu|policy|trace)_[a-z0-9_]+"`)
	for _, dir := range []string{"probe", "classify"} {
		root := filepath.Join("..", "..", "internal", dir)
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, literal := range codeLiteral.FindAllString(string(data), -1) {
				codes[strings.Trim(literal, `"`)] = true
			}
			return nil
		})
		if err != nil {
			t.Fatalf("read %s sources: %v", dir, err)
		}
	}

	var missing []string
	for code := range codes {
		if !known[code] {
			missing = append(missing, code)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Fatalf("reason codes without a glossary match: %s", strings.Join(missing, ", "))
	}
}

func TestEveryTemplateGlossMarkerExists(t *testing.T) {
	t.Parallel()

	file := loadGlossary(t)
	known := make(map[string]bool, len(file.Terms))
	for _, term := range file.Terms {
		known[term.ID] = true
	}

	marker := regexp.MustCompile(`data-gloss="([^"]+)"`)
	files, err := filepath.Glob(filepath.Join("templates", "*.html"))
	if err != nil {
		t.Fatalf("list templates: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no templates found")
	}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		for _, match := range marker.FindAllStringSubmatch(string(data), -1) {
			if !known[match[1]] {
				t.Errorf("%s uses data-gloss=%q, which is not in the glossary", path, match[1])
			}
		}
	}
}
