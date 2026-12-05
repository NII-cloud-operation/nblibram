package filter

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/ikawaha/kagome-dict/ipa"
	"github.com/ikawaha/kagome/v2/tokenizer"
	"github.com/spf13/viper"
	"github.com/zricethezav/gitleaks/v8/config"
	"github.com/zricethezav/gitleaks/v8/detect"

	nb "github.com/nii-cloud/nblibram/internal/notebook"
)

const GitleaksEnvVar = "NBLIBRAM_GITLEAKS_CONFIG"

const personNameRuleID = "person-name"

type Sanitizer struct {
	detector  *detect.Detector
	tokenizer *tokenizer.Tokenizer
	patterns  []*regexp.Regexp
	valueMap  map[string]replacement
	counter   map[string]int
}

type replacement struct {
	ruleID string
	num    int
}

// hit is a byte range of the text to be replaced by the label of value.
type hit struct {
	start, end int
	value      string
	ruleID     string
}

func NewSanitizer(detector *detect.Detector) (*Sanitizer, error) {
	t, err := tokenizer.New(ipa.Dict(), tokenizer.OmitBosEos())
	if err != nil {
		return nil, fmt.Errorf("loading morphological dictionary: %w", err)
	}
	return &Sanitizer{
		detector:  detector,
		tokenizer: t,
		valueMap:  make(map[string]replacement),
		counter:   make(map[string]int),
	}, nil
}

// ansiEscape matches ANSI CSI sequences such as the colors in Jupyter
// tracebacks and Ansible output.
var ansiEscape = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

// AddPatterns adds user patterns; matches of the Nth pattern are labeled
// [paramN_M].
func (s *Sanitizer) AddPatterns(patterns []string) error {
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return fmt.Errorf("invalid --pattern %q: %w", p, err)
		}
		s.patterns = append(s.patterns, re)
	}
	return nil
}

// Match is a byte range of a text and the label that replaces it.
type Match struct {
	Start, End int
	Label      string
}

// Find returns the ranges Sanitize replaces, in text order: matches of the
// user patterns, then secrets found by gitleaks, then person names found by
// morphological analysis; a match overlapping an earlier one is left to the
// earlier one.
func (s *Sanitizer) Find(text string) []Match {
	// Detect on a copy with ANSI sequences blanked to the same length, so
	// that "\x1b[0;33m10.0.0.1" still has a word boundary before the
	// address while the byte offsets stay valid for text.
	plain := ansiEscape.ReplaceAllStringFunc(text, func(m string) string {
		return strings.Repeat(" ", len(m))
	})
	var accepted []hit
	candidates := s.patternHits(plain)
	candidates = append(candidates, s.secretHits(plain)...)
	candidates = append(candidates, s.nameHits(plain)...)
	for _, h := range candidates {
		if !overlaps(accepted, h) {
			accepted = append(accepted, h)
		}
	}
	sort.Slice(accepted, func(i, j int) bool { return accepted[i].start < accepted[j].start })

	matches := make([]Match, len(accepted))
	for i, h := range accepted {
		matches[i] = Match{h.start, h.end, s.labelFor(h.value, h.ruleID)}
	}
	return matches
}

func (s *Sanitizer) Sanitize(text string) string {
	return replaceMatches(text, s.Find(text))
}

func replaceMatches(text string, matches []Match) string {
	if len(matches) == 0 {
		return text
	}
	var out strings.Builder
	last := 0
	for _, m := range matches {
		out.WriteString(text[last:m.Start])
		out.WriteString(m.Label)
		last = m.End
	}
	out.WriteString(text[last:])
	return out.String()
}

func (s *Sanitizer) patternHits(text string) []hit {
	var hits []hit
	for i, re := range s.patterns {
		ruleID := fmt.Sprintf("param%d", i+1)
		for _, loc := range re.FindAllStringIndex(text, -1) {
			if loc[0] == loc[1] {
				continue
			}
			hits = append(hits, hit{loc[0], loc[1], text[loc[0]:loc[1]], ruleID})
		}
	}
	return hits
}

// secretHits returns every occurrence of each secret gitleaks reports,
// longer secrets first so that "192.168.0.100" wins over "192.168.0.1".
func (s *Sanitizer) secretHits(text string) []hit {
	findings := s.detector.Detect(detect.Fragment{
		Raw:      text,
		FilePath: "notebook.ipynb",
	})
	seen := map[string]bool{}
	var secrets []hit
	for _, f := range findings {
		if f.Secret == "" || seen[f.Secret] {
			continue
		}
		seen[f.Secret] = true
		secrets = append(secrets, hit{value: f.Secret, ruleID: f.RuleID})
	}
	sort.SliceStable(secrets, func(i, j int) bool {
		return len(secrets[i].value) > len(secrets[j].value)
	})

	var hits []hit
	for _, sec := range secrets {
		for from := 0; ; {
			i := strings.Index(text[from:], sec.value)
			if i < 0 {
				break
			}
			start := from + i
			hits = append(hits, hit{start, start + len(sec.value), sec.value, sec.ruleID})
			from = start + len(sec.value)
		}
	}
	return hits
}

// nameHits returns the words the IPA dictionary tags as person names.
func (s *Sanitizer) nameHits(text string) []hit {
	var hits []hit
	for _, token := range s.tokenizer.Tokenize(text) {
		pos := token.POS()
		if len(pos) > 2 && pos[0] == "名詞" && pos[1] == "固有名詞" && pos[2] == "人名" {
			hits = append(hits, hit{token.Position, token.Position + len(token.Surface), token.Surface, personNameRuleID})
		}
	}
	return hits
}

func overlaps(accepted []hit, h hit) bool {
	for _, a := range accepted {
		if h.start < a.end && a.start < h.end {
			return true
		}
	}
	return false
}

func (s *Sanitizer) labelFor(secret, ruleID string) string {
	if r, exists := s.valueMap[secret]; exists {
		return fmt.Sprintf("[%s_%d]", r.ruleID, r.num)
	}
	s.counter[ruleID]++
	num := s.counter[ruleID]
	s.valueMap[secret] = replacement{ruleID: ruleID, num: num}
	return fmt.Sprintf("[%s_%d]", ruleID, num)
}

func (s *Sanitizer) SanitizeCells(cells []nb.Cell) {
	for i := range cells {
		for j, line := range cells[i].Source {
			cells[i].Source[j] = s.Sanitize(line)
		}
		s.sanitizeMap(cells[i].Metadata)
		for k := range cells[i].Outputs {
			out := &cells[i].Outputs[k]
			for j, line := range out.Text {
				out.Text[j] = s.Sanitize(line)
			}
			s.sanitizeMap(out.Data)
			if out.Evalue != "" {
				out.Evalue = s.Sanitize(out.Evalue)
			}
			for j, line := range out.Traceback {
				out.Traceback[j] = s.Sanitize(line)
			}
		}
	}
}

func (s *Sanitizer) sanitizeMap(m map[string]any) {
	for k, v := range m {
		switch val := v.(type) {
		case string:
			m[k] = s.Sanitize(val)
		case []interface{}:
			for i, item := range val {
				if str, ok := item.(string); ok {
					val[i] = s.Sanitize(str)
				}
			}
		case map[string]interface{}:
			s.sanitizeMap(val)
		}
	}
}

func (s *Sanitizer) SanitizeHeadings(headings []nb.Heading) {
	for i := range headings {
		headings[i].Title = s.Sanitize(headings[i].Title)
		headings[i].Preview = s.Sanitize(headings[i].Preview)
	}
}

func LoadDefault(noFilter bool) (*Sanitizer, error) {
	if noFilter {
		return nil, nil
	}

	path := os.Getenv(GitleaksEnvVar)
	if path == "" {
		fmt.Fprintf(os.Stderr, "nblibram: %s not set, using gitleaks default rules only\n", GitleaksEnvVar)
	}

	detector, err := NewDetector(path)
	if err != nil {
		return nil, fmt.Errorf("gitleaks init: %w", err)
	}

	return NewSanitizer(detector)
}

func NewDetector(configPath string) (*detect.Detector, error) {
	viper.SetConfigType("toml")
	if err := viper.ReadConfig(strings.NewReader(config.DefaultConfig)); err != nil {
		return nil, err
	}

	if configPath != "" {
		viper.SetConfigFile(configPath)
		if err := viper.MergeInConfig(); err != nil {
			return nil, fmt.Errorf("reading %s: %w", configPath, err)
		}
	}

	var vc config.ViperConfig
	if err := viper.Unmarshal(&vc); err != nil {
		return nil, err
	}
	cfg, err := vc.Translate()
	if err != nil {
		return nil, err
	}

	addBuiltinRules(&cfg)

	return detect.NewDetector(cfg), nil
}
