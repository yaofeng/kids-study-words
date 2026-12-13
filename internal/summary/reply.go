package summary

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Reply is a validated model reply for one round summary.
type Reply struct {
	Comment string
	Tips    []ReplyTip
}

// ReplyTip is the memory tip for one candidate word.
type ReplyTip struct {
	Word string
	Tip  string
}

const (
	minCommentRunes = 20
	maxCommentRunes = 90
	minTipRunes     = 8
	maxTipRunes     = 80
)

// ParseReply extracts and validates the model's JSON reply. Wrapper text and
// Markdown code fences are tolerated: the JSON is the span from the first {
// to the last }. The tips must cover exactly the candidate set once each; the
// returned tips follow candidate order, not model order. Errors are short so
// the caller can paste them into the one-shot repair prompt.
func ParseReply(raw string, candidates []TipCandidate) (Reply, error) {
	if !utf8.ValidString(raw) {
		return Reply{}, errors.New("回复不是有效的 UTF-8")
	}
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start < 0 || end < start {
		return Reply{}, errors.New("回复里没有 JSON 对象")
	}

	var body struct {
		Comment string `json:"comment"`
		Tips    []struct {
			Word string `json:"word"`
			Tip  string `json:"tip"`
		} `json:"tips"`
	}
	if err := json.Unmarshal([]byte(raw[start:end+1]), &body); err != nil {
		return Reply{}, errors.New("JSON 解析失败")
	}

	comment := strings.TrimSpace(body.Comment)
	if n := utf8.RuneCountInString(comment); n < minCommentRunes || n > maxCommentRunes {
		return Reply{}, fmt.Errorf("comment 需为 %d-%d 字", minCommentRunes, maxCommentRunes)
	}

	allowed := make(map[string]TipCandidate, len(candidates))
	for _, c := range candidates {
		allowed[normalizedWord(c.Word)] = c
	}
	byWord := make(map[string]string, len(body.Tips))
	for _, tip := range body.Tips {
		word := strings.TrimSpace(tip.Word)
		key := normalizedWord(word)
		if _, ok := allowed[key]; !ok {
			return Reply{}, fmt.Errorf("多出候选之外的单词 %q", word)
		}
		if _, dup := byWord[key]; dup {
			return Reply{}, fmt.Errorf("单词 %q 的技巧重复", word)
		}
		text := strings.TrimSpace(tip.Tip)
		if n := utf8.RuneCountInString(text); n < minTipRunes || n > maxTipRunes {
			return Reply{}, fmt.Errorf("单词 %q 的技巧需为 %d-%d 字", word, minTipRunes, maxTipRunes)
		}
		byWord[key] = text
	}
	for _, c := range candidates {
		if _, ok := byWord[normalizedWord(c.Word)]; !ok {
			return Reply{}, fmt.Errorf("缺少单词 %q 的技巧", c.Word)
		}
	}

	out := Reply{Comment: comment, Tips: make([]ReplyTip, 0, len(candidates))}
	for _, c := range candidates {
		out.Tips = append(out.Tips, ReplyTip{Word: c.Word, Tip: byWord[normalizedWord(c.Word)]})
	}
	return out, nil
}
