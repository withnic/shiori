package ignore

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"shiori/internal/shared/apperr"
	"shiori/internal/shared/pathutil"
)

var defaultExcludedDirs = map[string]struct{}{
	".git":         {},
	".shiori":      {},
	"node_modules": {},
	"target":       {},
	"dist":         {},
	"build":        {},
	"vendor":       {},
	".next":        {},
	".turbo":       {},
}

// IsDefaultExcludedDir reports whether name is a default excluded directory name.
func IsDefaultExcludedDir(name string) bool {
	_, ok := defaultExcludedDirs[name]
	return ok
}

// HasDefaultExcludedDir reports whether relPosix is inside (or, when isDir is true,
// is itself) a default excluded directory.
func HasDefaultExcludedDir(relPosix string, isDir bool) bool {
	clean := normalizeRel(relPosix)
	if clean == "" {
		return false
	}
	segs := strings.Split(clean, "/")
	limit := len(segs)
	if !isDir {
		limit = len(segs) - 1
	}
	for i := 0; i < limit; i++ {
		if IsDefaultExcludedDir(segs[i]) {
			return true
		}
	}
	return false
}

// IsNoiseFile reports whether the file basename matches standard noise patterns:
// *.lock, package-lock.json, Cargo.lock, go.sum, *.min.*, *.svg.
func IsNoiseFile(relPosix string) bool {
	clean := normalizeRel(relPosix)
	if clean == "" {
		return false
	}
	base := path.Base(clean)
	switch base {
	case "package-lock.json", "Cargo.lock", "go.sum":
		return true
	}
	if strings.HasSuffix(base, ".lock") || strings.HasSuffix(base, ".svg") {
		return true
	}
	if strings.Contains(base, ".min.") {
		return true
	}
	return false
}

type ruleSet struct {
	baseDir string // "" for repo root, or POSIX relative dir like "sub/dir"
	depth   int    // 0 for root, 1 for "sub", 2 for "sub/dir", ...
	rules   []rule
}

type rule struct {
	pattern  string
	negated  bool
	dirOnly  bool
	anchored bool
	segs     []string // pre-split segments for anchored patterns
}

// Matcher evaluates protected paths, default excluded directories, standard noise
// files, and root/subdirectory .gitignore rules.
type Matcher struct {
	sets []ruleSet
}

// NewMatcher returns an empty Matcher with built-in protected path, default
// excluded directory, and standard noise rules.
func NewMatcher() *Matcher {
	return &Matcher{}
}

// LoadMatcher walks repoRoot (without following symlinks and skipping default
// excluded directories) and loads all .gitignore files into a Matcher.
// Failures accessing repoRoot itself or reading a .gitignore file return
// E_IO_FAILURE; unreadable subdirectories are skipped so traversal continues.
func LoadMatcher(repoRoot string) (*Matcher, error) {
	return loadMatcher(repoRoot, os.ReadFile)
}

func loadMatcher(repoRoot string, readFile func(string) ([]byte, error)) (*Matcher, error) {
	if readFile == nil {
		readFile = os.ReadFile
	}
	info, err := os.Stat(repoRoot)
	if err != nil {
		return nil, apperr.IOFailure("stat repo root "+repoRoot, err)
	}
	if !info.IsDir() {
		return nil, apperr.IOFailure("repo root is not a directory: "+repoRoot, errors.New("not a directory"))
	}

	m := NewMatcher()
	err = filepath.WalkDir(repoRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if p == repoRoot {
				return apperr.IOFailure("walk repo root "+repoRoot, walkErr)
			}
			if filepath.Base(p) == ".gitignore" {
				return apperr.IOFailure("access gitignore "+p, walkErr)
			}
			// Unreadable subdirectories are skipped so traversal can continue.
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if p != repoRoot && IsDefaultExcludedDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != ".gitignore" {
			return nil
		}
		rel, relErr := filepath.Rel(repoRoot, filepath.Dir(p))
		if relErr != nil {
			return apperr.IOFailure("resolve relative path for "+p, relErr)
		}
		data, readErr := readFile(p)
		if readErr != nil {
			return apperr.IOFailure("read gitignore "+p, readErr)
		}
		m.AddGitIgnore(filepath.ToSlash(rel), data)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return m, nil
}

// AddGitIgnore parses .gitignore content rooted at baseDir ("" or "." for repo root).
// Deeper baseDir rule sets always take precedence over shallower ones.
func (m *Matcher) AddGitIgnore(baseDir string, content []byte) {
	normBase := normalizeRel(baseDir)
	rules := parseGitIgnore(content)
	if len(rules) == 0 {
		return
	}
	depth := 0
	if normBase != "" {
		depth = strings.Count(normBase, "/") + 1
	}
	m.sets = append(m.sets, ruleSet{
		baseDir: normBase,
		depth:   depth,
		rules:   rules,
	})
	sort.SliceStable(m.sets, func(i, j int) bool {
		return m.sets[i].depth < m.sets[j].depth
	})
}

// IsIgnored reports whether relPosix (a repo-relative POSIX path) should be
// excluded. Protected paths and default excluded directories can never be
// re-included by negation patterns.
func (m *Matcher) IsIgnored(relPosix string, isDir bool) bool {
	clean := normalizeRel(relPosix)
	if clean == "" {
		return false
	}

	// Protected paths and default excluded directories are never re-included.
	if pathutil.IsProtected(clean) {
		return true
	}
	if HasDefaultExcludedDir(clean, isDir) {
		return true
	}
	if !isDir && IsNoiseFile(clean) {
		return true
	}

	// If any ancestor directory is ignored by .gitignore, everything inside it is ignored.
	parts := strings.Split(clean, "/")
	for i := 1; i < len(parts); i++ {
		ancestor := strings.Join(parts[:i], "/")
		if m.matchGitIgnore(ancestor, true) {
			return true
		}
	}

	return m.matchGitIgnore(clean, isDir)
}

func (m *Matcher) matchGitIgnore(cleanRel string, isDir bool) bool {
	ignored := false
	for _, set := range m.sets {
		var relToBase string
		if set.baseDir == "" {
			relToBase = cleanRel
		} else {
			prefix := set.baseDir + "/"
			if !strings.HasPrefix(cleanRel, prefix) {
				continue
			}
			relToBase = cleanRel[len(prefix):]
		}
		for _, r := range set.rules {
			if r.matches(relToBase, isDir) {
				ignored = !r.negated
			}
		}
	}
	return ignored
}

func parseGitIgnore(content []byte) []rule {
	text := strings.ReplaceAll(string(content), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	rules := make([]rule, 0, len(lines))

	for _, raw := range lines {
		line := trimTrailingUnescapedSpaces(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}

		var r rule
		if strings.HasPrefix(line, "!") {
			r.negated = true
			line = line[1:]
		}
		if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
			line = line[1:]
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimRight(line, "/")
		}
		if line == "" {
			continue
		}

		if strings.ContainsRune(line, '/') {
			r.anchored = true
			line = strings.TrimPrefix(line, "/")
			if line == "" {
				continue
			}
			r.pattern = line
			r.segs = splitPatternSegments(line)
		} else {
			r.pattern = line
		}
		rules = append(rules, r)
	}
	return rules
}

func splitPatternSegments(pattern string) []string {
	segs := strings.Split(pattern, "/")
	// A trailing "/**" (as in "foo/**") matches entries inside "foo", not "foo" itself.
	if len(segs) > 1 && segs[len(segs)-1] == "**" {
		segs = append(segs[:len(segs)-1], "*", "**")
	}
	return segs
}

func (r rule) matches(relToBase string, isDir bool) bool {
	if r.dirOnly && !isDir {
		return false
	}
	if !r.anchored {
		return matchSegment(r.pattern, path.Base(relToBase))
	}
	tgtSegs := strings.Split(relToBase, "/")
	return matchSegments(r.segs, tgtSegs)
}

// matchSegments matches pattern path segments (supporting "**") against target path segments.
func matchSegments(patSegs, tgtSegs []string) bool {
	pLen := len(patSegs)
	tLen := len(tgtSegs)
	dp := make([][]bool, pLen+1)
	for i := range dp {
		dp[i] = make([]bool, tLen+1)
	}
	dp[0][0] = true
	for i := 1; i <= pLen; i++ {
		if patSegs[i-1] == "**" {
			dp[i][0] = dp[i-1][0]
		}
	}

	for i := 1; i <= pLen; i++ {
		for j := 1; j <= tLen; j++ {
			if patSegs[i-1] == "**" {
				dp[i][j] = dp[i-1][j] || dp[i][j-1]
			} else if matchSegment(patSegs[i-1], tgtSegs[j-1]) {
				dp[i][j] = dp[i-1][j-1]
			}
		}
	}
	return dp[pLen][tLen]
}

// matchSegment matches a single path segment with '*', '?' and '\' escapes.
func matchSegment(pat, s string) bool {
	type patToken struct {
		r       rune
		wild    bool // '*'
		anyChar bool // '?'
	}

	var tokens []patToken
	patRunes := []rune(pat)
	for i := 0; i < len(patRunes); i++ {
		switch patRunes[i] {
		case '\\':
			if i+1 < len(patRunes) {
				i++
				tokens = append(tokens, patToken{r: patRunes[i]})
			} else {
				tokens = append(tokens, patToken{r: '\\'})
			}
		case '*':
			if len(tokens) == 0 || !tokens[len(tokens)-1].wild {
				tokens = append(tokens, patToken{wild: true})
			}
		case '?':
			tokens = append(tokens, patToken{anyChar: true})
		default:
			tokens = append(tokens, patToken{r: patRunes[i]})
		}
	}

	sRunes := []rune(s)
	pLen := len(tokens)
	sLen := len(sRunes)
	prev := make([]bool, sLen+1)
	curr := make([]bool, sLen+1)
	prev[0] = true

	for i := 1; i <= pLen; i++ {
		tok := tokens[i-1]
		curr[0] = tok.wild && prev[0]
		for j := 1; j <= sLen; j++ {
			if tok.wild {
				curr[j] = prev[j] || curr[j-1]
			} else if tok.anyChar || tok.r == sRunes[j-1] {
				curr[j] = prev[j-1]
			} else {
				curr[j] = false
			}
		}
		prev, curr = curr, prev
		for j := range curr {
			curr[j] = false
		}
	}
	return prev[sLen]
}

func trimTrailingUnescapedSpaces(s string) string {
	end := len(s)
	for end > 0 && s[end-1] == ' ' {
		// Count consecutive preceding backslashes.
		bs := 0
		for i := end - 2; i >= 0 && s[i] == '\\'; i-- {
			bs++
		}
		if bs%2 == 1 {
			// Escaped space; stop trimming.
			break
		}
		end--
	}
	return s[:end]
}

func normalizeRel(p string) string {
	if p == "" {
		return ""
	}
	norm := pathutil.NormalizePOSIX(p)
	norm = strings.TrimPrefix(norm, "./")
	norm = strings.TrimPrefix(norm, "/")
	if norm == "." || norm == "" {
		return ""
	}
	return norm
}
