package chat

import (
	"strings"
	"unicode"
)

// OutputGate buffers model text into sentence-ish segments and performs the
// local recall answer-leak check across segment boundaries.
type OutputGate struct {
	maxSegmentRunes int
	buf             []rune

	hidden      [][]rune
	hiddenMax   int
	emittedNorm []rune
}

// NewOutputGate creates a gate that cuts segments at sentence punctuation or
// maxSegmentRunes runes (default 60).
func NewOutputGate(maxSegmentRunes int) *OutputGate {
	if maxSegmentRunes <= 0 {
		maxSegmentRunes = 60
	}
	return &OutputGate{maxSegmentRunes: maxSegmentRunes}
}

func normalizeForMatch(raw string) []rune {
	lower := strings.ToLower(raw)
	out := make([]rune, 0, len(lower))
	for _, r := range lower {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, r)
		}
	}
	return out
}

func isSegmentBoundary(r rune) bool {
	switch r {
	case '。', '！', '？', '!', '?', '.', '\n':
		return true
	}
	return false
}

// SetHiddenAnswer installs the secret lines for the active recall card. Pass
// nil to clear.
func (g *OutputGate) SetHiddenAnswer(lines []string) {
	g.hidden = nil
	g.hiddenMax = 0
	for _, line := range lines {
		norm := normalizeForMatch(line)
		if len(norm) == 0 {
			continue
		}
		g.hidden = append(g.hidden, norm)
		if len(norm) > g.hiddenMax {
			g.hiddenMax = len(norm)
		}
	}
}

// Push appends a delta and returns every complete candidate segment.
func (g *OutputGate) Push(delta string) []string {
	g.buf = append(g.buf, []rune(delta)...)
	var out []string
	for {
		if len(g.buf) == 0 {
			break
		}
		cut := -1
		limit := len(g.buf)
		if limit > g.maxSegmentRunes {
			limit = g.maxSegmentRunes
		}
		for i := 0; i < limit; i++ {
			if isSegmentBoundary(g.buf[i]) || i == g.maxSegmentRunes-1 {
				cut = i + 1
				break
			}
		}
		if cut < 0 {
			break
		}
		out = append(out, string(g.buf[:cut]))
		g.buf = g.buf[cut:]
	}
	return out
}

// Flush returns any remaining buffered text as one final candidate.
func (g *OutputGate) Flush() []string {
	if len(g.buf) == 0 {
		return nil
	}
	out := string(g.buf)
	g.buf = nil
	return []string{out}
}

// CheckLocal reports whether candidate plus the last L-1 normalized emitted
// runes is free of the hidden secret lines.
func (g *OutputGate) CheckLocal(candidate string) bool {
	if len(g.hidden) == 0 || g.hiddenMax == 0 {
		return true
	}
	window := g.windowRunes(candidate)
	for _, secret := range g.hidden {
		if runesContains(window, secret) {
			return false
		}
	}
	return true
}

func (g *OutputGate) windowRunes(candidate string) []rune {
	keep := g.hiddenMax - 1
	if keep < 0 {
		keep = 0
	}
	tail := g.emittedNorm
	if len(tail) > keep {
		tail = tail[len(tail)-keep:]
	}
	window := make([]rune, 0, len(tail)+len(candidate))
	window = append(window, tail...)
	window = append(window, normalizeForMatch(candidate)...)
	return window
}

// WindowText returns the raw emitted tail plus candidate for the server topic
// checker (raw text carries punctuation the model can reason about).
func (g *OutputGate) WindowText(candidate string) string {
	keep := g.hiddenMax - 1
	if keep < 0 {
		keep = 0
	}
	tail := g.emittedNorm
	if len(tail) > keep {
		tail = tail[len(tail)-keep:]
	}
	return string(tail) + candidate
}

// MarkEmitted records already-emitted text so secrets spanning segment
// boundaries are still caught.
func (g *OutputGate) MarkEmitted(segment string) {
	g.emittedNorm = append(g.emittedNorm, normalizeForMatch(segment)...)
	keep := 64
	if g.hiddenMax-1 > keep {
		keep = g.hiddenMax - 1
	}
	if len(g.emittedNorm) > keep {
		g.emittedNorm = g.emittedNorm[len(g.emittedNorm)-keep:]
	}
}

func runesContains(haystack, needle []rune) bool {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return false
	}
	for i := 0; i <= len(haystack)-len(needle); i++ {
		match := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func translationLines(translation string) []string {
	raw := strings.Split(translation, "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}
