package filter

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	nb "github.com/nii-cloud/nblibram/internal/notebook"
)

func newTestSanitizer(t *testing.T) *Sanitizer {
	t.Helper()
	d, err := NewDetector("")
	if err != nil {
		t.Fatalf("NewDetector: %v", err)
	}
	s, err := NewSanitizer(d)
	if err != nil {
		t.Fatalf("NewSanitizer: %v", err)
	}
	return s
}

func TestSanitizeDetectsToken(t *testing.T) {
	s := newTestSanitizer(t)
	input := `token = "ghp_R2D2c3POxWfYz9AqBmNjKlHgTsUvXw0123"`
	result := s.Sanitize(input)
	if strings.Contains(result, "ghp_R2D2c3POxWfYz9AqBmNjKlHgTsUvXw0123") {
		t.Error("secret was not sanitized")
	}
	if !strings.Contains(result, "[") {
		t.Error("expected replacement label in output")
	}
}

func TestSanitizeCleanText(t *testing.T) {
	s := newTestSanitizer(t)
	input := "print('hello world')"
	result := s.Sanitize(input)
	if result != input {
		t.Errorf("clean text was modified: %q", result)
	}
}

func TestSanitizeEquivalence(t *testing.T) {
	s := newTestSanitizer(t)
	secret := "ghp_R2D2c3POxWfYz9AqBmNjKlHgTsUvXw0123"
	r1 := s.Sanitize(`a = "` + secret + `"`)
	r2 := s.Sanitize(`b = "` + secret + `"`)

	label1 := extractLabel(r1)
	label2 := extractLabel(r2)
	if label1 != label2 {
		t.Errorf("same secret got different labels: %s vs %s", label1, label2)
	}
}

func TestSanitizeIPv4(t *testing.T) {
	s := newTestSanitizer(t)
	input := `server = "10.0.0.5"`
	result := s.Sanitize(input)
	if strings.Contains(result, "10.0.0.5") {
		t.Fatal("SECURITY: IPv4 address was not sanitized")
	}
	if !strings.Contains(result, "[ipv4-address_") {
		t.Errorf("expected [ipv4-address_N] label, got %q", result)
	}
}

func TestSanitizeIPv4Loopback(t *testing.T) {
	s := newTestSanitizer(t)
	input := `server = "127.0.0.1"`
	result := s.Sanitize(input)
	if !strings.Contains(result, "127.0.0.1") {
		t.Errorf("loopback should not be sanitized, got %q", result)
	}
}

func TestSanitizeIPv4BindAll(t *testing.T) {
	s := newTestSanitizer(t)
	input := `bind = "0.0.0.0"`
	result := s.Sanitize(input)
	if !strings.Contains(result, "0.0.0.0") {
		t.Errorf("0.0.0.0 should not be sanitized, got %q", result)
	}
}

func TestSanitizeIPv4Equivalence(t *testing.T) {
	s := newTestSanitizer(t)
	r1 := s.Sanitize(`a = "10.0.0.5"`)
	r2 := s.Sanitize(`b = "192.168.1.100"`)
	r3 := s.Sanitize(`c = "10.0.0.5"`)

	l1 := extractLabel(r1)
	l2 := extractLabel(r2)
	l3 := extractLabel(r3)

	if l1 == l2 {
		t.Error("different IPs should get different labels")
	}
	if l1 != l3 {
		t.Errorf("same IP should get same label: %s vs %s", l1, l3)
	}
}

func TestSanitizeIPv4PrefixOverlap(t *testing.T) {
	s := newTestSanitizer(t)
	input := `hosts = ["192.168.0.1", "192.168.0.100", "192.168.0.1"]`
	result := s.Sanitize(input)

	// Both IPs must be sanitized
	if strings.Contains(result, "192.168.0.1") {
		t.Fatalf("SECURITY: IP address was not sanitized: %s", result)
	}

	// "192.168.0.100" must not become "[ipv4-address_N]00"
	if strings.Contains(result, "]00") {
		t.Fatalf("partial-match corruption: %s", result)
	}

	// Different IPs must get different labels
	labels := extractAllLabels(result)
	if len(labels) < 3 {
		t.Fatalf("expected at least 3 labels, got %d in %s", len(labels), result)
	}
	// labels[0] and labels[2] should match (same IP: 192.168.0.1)
	if labels[0] != labels[2] {
		t.Errorf("same IP got different labels: %s vs %s", labels[0], labels[2])
	}
	// labels[0] and labels[1] should differ (different IPs)
	if labels[0] == labels[1] {
		t.Errorf("different IPs got same label: %s", labels[0])
	}
}

func TestSanitizeDomain(t *testing.T) {
	s := newTestSanitizer(t)
	input := `url = "https://api.example.com/v1"`
	result := s.Sanitize(input)
	if result != `url = "https://[domain-name_1]/v1"` {
		t.Fatalf("SECURITY: domain name was not sanitized as a whole: %q", result)
	}
}

func TestSanitizeDomainLeavesUnrelatedText(t *testing.T) {
	s := newTestSanitizer(t)
	input := `!pip install numpy --index-url https://api.example.com`
	if result := s.Sanitize(input); result != `!pip install numpy --index-url https://[domain-name_1]` {
		t.Errorf("text around a domain was modified: %q", result)
	}
}

func TestSanitizeDomainRequiresTLDBoundary(t *testing.T) {
	s := newTestSanitizer(t)
	input := `name = "example.community"`
	if result := s.Sanitize(input); result != input {
		t.Errorf("non-domain was modified: %q", result)
	}
}

func TestSanitizeIPv4AfterANSIColor(t *testing.T) {
	s := newTestSanitizer(t)
	input := "\x1b[0;33m203.0.113.11 | CHANGED | rc=0 >>\x1b[0m\n"
	want := "\x1b[0;33m[ipv4-address_1] | CHANGED | rc=0 >>\x1b[0m\n"
	if result := s.Sanitize(input); result != want {
		t.Fatalf("SECURITY: IP address after ANSI color was not sanitized: %q", result)
	}
}

func TestSanitizeDomainAfterANSIColor(t *testing.T) {
	s := newTestSanitizer(t)
	input := "\x1b[0;32mok: [api.example.com]\x1b[0m"
	want := "\x1b[0;32mok: [[domain-name_1]]\x1b[0m"
	if result := s.Sanitize(input); result != want {
		t.Fatalf("SECURITY: domain after ANSI color was not sanitized: %q", result)
	}
}

func TestSanitizeANSIColorBeforeDomainKeepsEscape(t *testing.T) {
	s := newTestSanitizer(t)
	input := "\x1b[0;33mapi.example.com\x1b[0m"
	want := "\x1b[0;33m[domain-name_1]\x1b[0m"
	if result := s.Sanitize(input); result != want {
		t.Fatalf("ANSI escape was corrupted or domain not sanitized: %q", result)
	}
}

func TestSanitizePersonName(t *testing.T) {
	s := newTestSanitizer(t)
	input := "担当は田中さんです。田中さんと佐藤さんが確認した。"
	want := "担当は[person-name_1]さんです。[person-name_1]さんと[person-name_2]さんが確認した。"
	if result := s.Sanitize(input); result != want {
		t.Fatalf("SECURITY: person names were not sanitized as expected: %q", result)
	}
}

func TestSanitizePersonNameLeavesWordsContainingIt(t *testing.T) {
	s := newTestSanitizer(t)
	input := "誠実に対応する。誠さんに連絡。"
	want := "誠実に対応する。[person-name_1]さんに連絡。"
	if result := s.Sanitize(input); result != want {
		t.Errorf("word containing a name was modified: %q", result)
	}
}

func TestSanitizeCodeWithoutNames(t *testing.T) {
	s := newTestSanitizer(t)
	input := "df = pd.read_csv('data.csv')  # データを読み込む"
	if result := s.Sanitize(input); result != input {
		t.Errorf("text without names was modified: %q", result)
	}
}

func TestSanitizeDifferentSecrets(t *testing.T) {
	s := newTestSanitizer(t)
	r1 := s.Sanitize(`a = "ghp_R2D2c3POxWfYz9AqBmNjKlHgTsUvXw0123"`)
	r2 := s.Sanitize(`b = "ghp_X9Y8z7W6v5U4t3S2r1Q0p9O8n7M6l5K4j3I2"`)

	label1 := extractLabel(r1)
	label2 := extractLabel(r2)
	if label1 == label2 {
		t.Error("different secrets should get different labels")
	}
}

func TestSanitizeCells(t *testing.T) {
	s := newTestSanitizer(t)
	cells := []nb.Cell{
		{
			CellType: "code",
			Source:   nb.NBSource{`token = "ghp_R2D2c3POxWfYz9AqBmNjKlHgTsUvXw0123"`},
		},
	}
	s.SanitizeCells(cells)
	if strings.Contains(cells[0].Source[0], "ghp_") {
		t.Error("cell source was not sanitized")
	}
}

func TestSanitizeCellsOutputData(t *testing.T) {
	s := newTestSanitizer(t)
	secret := `token = "ghp_R2D2c3POxWfYz9AqBmNjKlHgTsUvXw0123"`
	cells := []nb.Cell{
		{
			CellType: "code",
			Source:   nb.NBSource{"print(1)"},
			Outputs: []nb.Output{
				{
					OutputType: "execute_result",
					Data: nb.OutputData{
						"text/plain": secret,
						"text/html":  []interface{}{secret},
					},
				},
			},
		},
	}
	s.SanitizeCells(cells)
	data := cells[0].Outputs[0].Data
	if str, ok := data["text/plain"].(string); ok && strings.Contains(str, "ghp_") {
		t.Fatal("SECURITY: output data text/plain was not sanitized")
	}
	if arr, ok := data["text/html"].([]interface{}); ok {
		if str, ok := arr[0].(string); ok && strings.Contains(str, "ghp_") {
			t.Fatal("SECURITY: output data text/html array was not sanitized")
		}
	}
}

func TestSanitizeCellsMetadata(t *testing.T) {
	s := newTestSanitizer(t)
	secret := `token = "ghp_R2D2c3POxWfYz9AqBmNjKlHgTsUvXw0123"`
	cells := []nb.Cell{
		{
			CellType: "code",
			Source:   nb.NBSource{"x = 1"},
			Metadata: map[string]any{
				"note": secret,
				"nested": map[string]interface{}{
					"key": secret,
				},
			},
		},
	}
	s.SanitizeCells(cells)
	if str, ok := cells[0].Metadata["note"].(string); ok && strings.Contains(str, "ghp_") {
		t.Fatal("SECURITY: cell metadata was not sanitized")
	}
	nested := cells[0].Metadata["nested"].(map[string]interface{})
	if str, ok := nested["key"].(string); ok && strings.Contains(str, "ghp_") {
		t.Fatal("SECURITY: nested cell metadata was not sanitized")
	}
}

func TestSanitizeCellsOutputs(t *testing.T) {
	s := newTestSanitizer(t)
	// Use full assignment context so gitleaks keyword prefilter triggers
	secret := `token = "ghp_R2D2c3POxWfYz9AqBmNjKlHgTsUvXw0123"`
	cells := []nb.Cell{
		{
			CellType: "code",
			Source:   nb.NBSource{"print(1)"},
			Outputs: []nb.Output{
				{
					OutputType: "stream",
					Text:       nb.NBSource{secret},
				},
				{
					OutputType: "error",
					Evalue:     secret,
					Traceback:  []string{secret},
				},
			},
		},
	}
	s.SanitizeCells(cells)
	if strings.Contains(cells[0].Outputs[0].Text[0], "ghp_") {
		t.Error("output text was not sanitized")
	}
	if strings.Contains(cells[0].Outputs[1].Evalue, "ghp_") {
		t.Error("evalue was not sanitized")
	}
	if strings.Contains(cells[0].Outputs[1].Traceback[0], "ghp_") {
		t.Error("traceback was not sanitized")
	}
}

func TestSanitizeHeadings(t *testing.T) {
	s := newTestSanitizer(t)
	headings := []nb.Heading{
		{Level: 1, Title: `Setup token = "ghp_R2D2c3POxWfYz9AqBmNjKlHgTsUvXw0123"`, Preview: "some preview"},
	}
	s.SanitizeHeadings(headings)
	if strings.Contains(headings[0].Title, "ghp_") {
		t.Error("heading title was not sanitized")
	}
}

func TestLoadDefaultNoFilter(t *testing.T) {
	s, err := LoadDefault(true)
	if err != nil {
		t.Fatal(err)
	}
	if s != nil {
		t.Error("expected nil when noFilter=true")
	}
}

func TestLoadDefaultWithFilter(t *testing.T) {
	s, err := LoadDefault(false)
	if err != nil {
		t.Fatal(err)
	}
	if s == nil {
		t.Error("expected non-nil sanitizer")
	}
}

func TestLoadDefaultInvalidConfig(t *testing.T) {
	path := t.TempDir() + "/.gitleaks.toml"
	if err := os.WriteFile(path, []byte("[[rules]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(GitleaksEnvVar, path)

	s, err := LoadDefault(false)
	if err == nil {
		t.Fatal("SECURITY: invalid gitleaks config must fail instead of disabling the filter")
	}
	if s != nil {
		t.Error("expected nil sanitizer on error")
	}
}

func TestFilterRunInvalidConfigFails(t *testing.T) {
	path := t.TempDir() + "/.gitleaks.toml"
	if err := os.WriteFile(path, []byte("[[rules]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(GitleaksEnvVar, path)

	if err := Run([]string{"--file", "../../testdata/basic.ipynb"}); err == nil {
		t.Fatal("SECURITY: filter must fail instead of passing the notebook through unsanitized")
	}
}

func TestSanitizePatterns(t *testing.T) {
	s := newTestSanitizer(t)
	if err := s.AddPatterns([]string{`host-\d+`, `tanaka`}); err != nil {
		t.Fatal(err)
	}
	input := "host-01 host-02 tanaka host-01"
	want := "[param1_1] [param1_2] [param2_1] [param1_1]"
	if result := s.Sanitize(input); result != want {
		t.Fatalf("SECURITY: patterns were not sanitized as expected: %q", result)
	}
}

func TestSanitizePatternTakesPrecedence(t *testing.T) {
	s := newTestSanitizer(t)
	if err := s.AddPatterns([]string{`api\.example\.com`}); err != nil {
		t.Fatal(err)
	}
	input := "url = https://api.example.com"
	want := "url = https://[param1_1]"
	if result := s.Sanitize(input); result != want {
		t.Fatalf("pattern match was not preferred over built-in rules: %q", result)
	}
}

func TestAddPatternsInvalid(t *testing.T) {
	s := newTestSanitizer(t)
	if err := s.AddPatterns([]string{`(`}); err == nil {
		t.Fatal("expected error for invalid pattern")
	}
}

func TestFilterRunWithPattern(t *testing.T) {
	nbJSON := `{"cells":[{"cell_type":"code","metadata":{},"outputs":[],"source":["project = 'alpha-secret'"]}],"nbformat":4,"nbformat_minor":5}`
	old := os.Stdin
	r, w, _ := os.Pipe()
	w.WriteString(nbJSON)
	w.Close()
	os.Stdin = r
	defer func() { os.Stdin = old }()

	out := captureStdout(t, func() {
		if err := Run([]string{"--pattern", `alpha-\w+`}); err != nil {
			t.Fatal(err)
		}
	})
	if strings.Contains(out, "alpha-secret") || !strings.Contains(out, "[param1_1]") {
		t.Fatalf("SECURITY: --pattern match was not sanitized: %s", out)
	}
}

func TestNewDetectorDefault(t *testing.T) {
	d, err := NewDetector("")
	if err != nil {
		t.Fatal(err)
	}
	if d == nil {
		t.Error("expected non-nil detector")
	}
}

func TestFilterRunWithEmptyNotebook(t *testing.T) {
	nbJSON := `{"cells":[],"nbformat":4,"nbformat_minor":5}`
	old := os.Stdin
	r, w, _ := os.Pipe()
	w.WriteString(nbJSON)
	w.Close()
	os.Stdin = r

	out := captureStdout(t, func() {
		if err := Run([]string{}); err != nil {
			t.Fatal(err)
		}
	})

	os.Stdin = old

	if !strings.Contains(out, "cells") {
		t.Error("expected output with cells")
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	fn()
	w.Close()
	os.Stdout = old
	var buf bytes.Buffer
	buf.ReadFrom(r)
	return buf.String()
}

func TestFilterRunWithSanitization(t *testing.T) {
	nbJSON := map[string]interface{}{
		"cells": []interface{}{
			map[string]interface{}{
				"cell_type": "code",
				"source":    []interface{}{`token = "ghp_R2D2c3POxWfYz9AqBmNjKlHgTsUvXw0123"`},
				"outputs":   []interface{}{},
			},
		},
		"nbformat":       4,
		"nbformat_minor": 5,
	}
	data, _ := json.Marshal(nbJSON)

	old := os.Stdin
	r, w, _ := os.Pipe()
	w.Write(data)
	w.Close()
	os.Stdin = r

	out := captureStdout(t, func() {
		if err := Run([]string{}); err != nil {
			t.Fatal(err)
		}
	})

	os.Stdin = old

	if strings.Contains(out, "ghp_R2D2c3POxWfYz9AqBmNjKlHgTsUvXw0123") {
		t.Error("secret was not filtered")
	}
}

func TestSanitizeRawNotebook(t *testing.T) {
	s := newTestSanitizer(t)
	secret := `token = "ghp_R2D2c3POxWfYz9AqBmNjKlHgTsUvXw0123"`
	nbJSON := `{"cells":[{"cell_type":"code","source":["` + jsonEscape(secret) + `"],"metadata":{"tag":"` + jsonEscape(secret) + `"},"outputs":[{"output_type":"stream","text":["` + jsonEscape(secret) + `"]},{"output_type":"error","evalue":"` + jsonEscape(secret) + `","traceback":["` + jsonEscape(secret) + `"]},{"output_type":"execute_result","data":{"text/plain":"` + jsonEscape(secret) + `"}}]}],"metadata":{"info":"` + jsonEscape(secret) + `"},"nbformat":4,"nbformat_minor":5}`

	// Feed through the filter pipeline
	old := os.Stdin
	r, w, _ := os.Pipe()
	w.WriteString(nbJSON)
	w.Close()
	os.Stdin = r

	notebook, err := nb.Read("")
	os.Stdin = old
	if err != nil {
		t.Fatal(err)
	}

	sanitize := s.Sanitize

	for i, raw := range notebook.CellsRaw {
		notebook.CellsRaw[i], err = nb.SanitizeCellRaw(raw, sanitize, func(_, _, data string) (string, error) { return data, nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	notebook.SanitizeRawTopField("metadata", sanitize)

	// Verify: re-read the sanitized cell
	var cell nb.Cell
	if err := json.Unmarshal(notebook.CellsRaw[0], &cell); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cell.Source[0], "ghp_") {
		t.Fatal("SECURITY: cell source not sanitized")
	}
	if str, ok := cell.Metadata["tag"].(string); ok && strings.Contains(str, "ghp_") {
		t.Fatal("SECURITY: cell metadata not sanitized")
	}
	if strings.Contains(cell.Outputs[0].Text[0], "ghp_") {
		t.Fatal("SECURITY: stream text not sanitized")
	}
	if strings.Contains(cell.Outputs[1].Evalue, "ghp_") {
		t.Fatal("SECURITY: evalue not sanitized")
	}
	if strings.Contains(cell.Outputs[1].Traceback[0], "ghp_") {
		t.Fatal("SECURITY: traceback not sanitized")
	}
	if str, ok := cell.Outputs[2].Data["text/plain"].(string); ok && strings.Contains(str, "ghp_") {
		t.Fatal("SECURITY: output data not sanitized")
	}

	// Verify notebook metadata
	var meta map[string]interface{}
	for _, f := range notebook.RawTopFields() {
		if f.Key == "metadata" {
			json.Unmarshal(f.Value, &meta)
		}
	}
	if meta != nil {
		if str, ok := meta["info"].(string); ok && strings.Contains(str, "ghp_") {
			t.Fatal("SECURITY: notebook metadata not sanitized")
		}
	}
}

func TestRunFilterFile(t *testing.T) {
	out := captureStdout(t, func() {
		if err := Run([]string{"-file", "../../testdata/basic.ipynb"}); err != nil {
			t.Fatal(err)
		}
	})
	if strings.Contains(out, "ghp_R2D2c3POxWfYz9AqBmNjKlHgTsUvXw0123") {
		t.Fatal("SECURITY: secret not sanitized in filter output")
	}
	if !strings.Contains(out, "cells") {
		t.Error("expected valid notebook JSON")
	}
}

func TestRunFilterInPlace(t *testing.T) {
	// Copy testdata to temp file
	data, err := os.ReadFile("../../testdata/basic.ipynb")
	if err != nil {
		t.Fatal(err)
	}
	tmp, err := os.CreateTemp("", "nblibram-test-*.ipynb")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmp.Name())
	tmp.Write(data)
	tmp.Close()

	if err := Run([]string{"-file", tmp.Name(), "-i"}); err != nil {
		t.Fatal(err)
	}

	result, err := os.ReadFile(tmp.Name())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(result), "ghp_R2D2c3POxWfYz9AqBmNjKlHgTsUvXw0123") {
		t.Fatal("SECURITY: secret not sanitized in in-place filter")
	}
}

func jsonEscape(s string) string {
	b, _ := json.Marshal(s)
	// Strip surrounding quotes
	return string(b[1 : len(b)-1])
}

func extractLabel(s string) string {
	start := strings.Index(s, "[")
	end := strings.Index(s, "]")
	if start < 0 || end < 0 {
		return ""
	}
	return s[start : end+1]
}

func extractAllLabels(s string) []string {
	re := regexp.MustCompile(`\[[a-zA-Z0-9_-]+_\d+\]`)
	return re.FindAllString(s, -1)
}
