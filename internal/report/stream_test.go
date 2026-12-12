package report

import (
	"strings"
	"testing"
)

func collectStream(t *testing.T, raw string, chunk func(string) []string) []StreamEvent {
	t.Helper()
	cands := map[Key]CandidateWord{{7, 101}: {NotebookID: 7, WordID: 101, Word: "apple"}}
	names := map[int64]string{7: "Unit 3"}
	var events []StreamEvent
	ex := NewFieldExtractor(cands, names, func(ev StreamEvent) { events = append(events, ev) })
	for _, part := range chunk(raw) {
		ex.Write(part)
	}
	ex.Close()
	return events
}

func whole(raw string) []string { return []string{raw} }

func byRune(raw string) []string {
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		out = append(out, string(r))
	}
	return out
}

func TestFieldExtractorEmitsOnlyParsedText(t *testing.T) {
	raw := `{"schema_version":1,"report_date":"2026-12-11","score":86,"newly_learned_count":4,` +
		`"comment":"今天你认识了 apple。","next_step":"明天先回忆前 10 个。",` +
		`"recommendations":[{"notebook_id":7,"word_id":101,"reason":"刚刚学会，再练一次。"}]}`
	events := collectStream(t, raw, byRune)
	var comment, nextStep, reason strings.Builder
	var score int
	for _, ev := range events {
		switch ev.Type {
		case "score":
			score = ev.Value
		case "comment_delta":
			comment.WriteString(ev.Text)
		case "next_step_delta":
			nextStep.WriteString(ev.Text)
		case "reason_delta":
			reason.WriteString(ev.Text)
		case "recommendation_start":
			if ev.Word != "apple" || ev.Notebook != "Unit 3" {
				t.Fatalf("bad start: %+v", ev)
			}
		}
		if strings.Contains(ev.Text, "schema_version") || strings.Contains(ev.Text, "recommendations") ||
			strings.Contains(ev.Text, `"comment"`) {
			t.Fatalf("leaked raw JSON: %+v", ev)
		}
	}
	if score != 86 || comment.String() != "今天你认识了 apple。" ||
		nextStep.String() != "明天先回忆前 10 个。" || reason.String() != "刚刚学会，再练一次。" {
		t.Fatalf("score=%d comment=%q next=%q reason=%q", score, comment.String(), nextStep.String(), reason.String())
	}
}

func TestFieldExtractorHandlesEscapes(t *testing.T) {
	raw := `{"score":86,"comment":"\u4F60\u597D\n\"\u5F15\u53F7\"\\\u659C\u6760\/\uD83D\uDE00",` +
		`"next_step":"n","recommendations":[{"notebook_id":7,"word_id":101,"reason":"r\uD83D\uDE00"}]}`
	wantComment := "你好\n\"引号\"\\斜杠/😀"
	wantReason := "r😀"
	for _, chunk := range [][]string{byRune(raw), splitEvery(raw, 2), splitEvery(raw, 3), splitEvery(raw, 5)} {
		var comment, reason strings.Builder
		events := collectStream(t, raw, func(string) []string { return chunk })
		for _, ev := range events {
			switch ev.Type {
			case "comment_delta":
				comment.WriteString(ev.Text)
			case "reason_delta":
				reason.WriteString(ev.Text)
			}
		}
		if comment.String() != wantComment {
			t.Fatalf("comment=%q want %q", comment.String(), wantComment)
		}
		if reason.String() != wantReason {
			t.Fatalf("reason=%q want %q", reason.String(), wantReason)
		}
	}
}

func TestFieldExtractorSkipsUnknownNesting(t *testing.T) {
	raw := `{"meta":{"score":999,"comment":"fake"},"list":[{"score":1,"comment":"x"}],` +
		`"score":86,"comment":"real","next_step":"n","recommendations":[]}`
	events := collectStream(t, raw, byRune)
	var comment strings.Builder
	var score int
	for _, ev := range events {
		switch ev.Type {
		case "score":
			score = ev.Value
		case "comment_delta":
			comment.WriteString(ev.Text)
		}
	}
	if score != 86 || comment.String() != "real" {
		t.Fatalf("score=%d comment=%q events=%+v", score, comment.String(), events)
	}
}

func TestFieldExtractorBuffersReasonBeforeIDs(t *testing.T) {
	raw := `{"score":86,"comment":"c","next_step":"n",` +
		`"recommendations":[{"reason":"先理由","word_id":101,"notebook_id":7}]}`
	events := collectStream(t, raw, byRune)
	startAt, firstReason := -1, -1
	var reason strings.Builder
	for i, ev := range events {
		if ev.Type == "recommendation_start" && startAt < 0 {
			startAt = i
		}
		if ev.Type == "reason_delta" {
			if firstReason < 0 {
				firstReason = i
			}
			reason.WriteString(ev.Text)
		}
	}
	if startAt < 0 || firstReason < 0 || startAt > firstReason {
		t.Fatalf("startAt=%d firstReason=%d events=%+v", startAt, firstReason, events)
	}
	if reason.String() != "先理由" {
		t.Fatalf("reason=%q", reason.String())
	}
}

func TestFieldExtractorAcceptsAliases(t *testing.T) {
	cases := []struct {
		numberKey string
		stepKey   string
	}{
		{"new_words_learned", "next_suggestion"},
		{"new_learning_count", "next_step_advice"},
	}
	for _, tc := range cases {
		raw := `{"score":55,"` + tc.numberKey + `":3,"comment":"c","` + tc.stepKey +
			`":"下次先复习 pear6。","recommendations":[{"notebook_id":7,"word_id":101,"reason":"r"}]}`
		events := collectStream(t, raw, byRune)
		newly := -1
		var next strings.Builder
		for _, ev := range events {
			switch ev.Type {
			case "newly_learned_count":
				newly = ev.Value
			case "next_step_delta":
				next.WriteString(ev.Text)
			}
		}
		if newly != 3 || next.String() != "下次先复习 pear6。" {
			t.Fatalf("%s/%s: newly=%d next=%q", tc.numberKey, tc.stepKey, newly, next.String())
		}
	}
}

func TestFieldExtractorSplitAtEveryASCIIByte(t *testing.T) {
	raw := `{"schema_version":1,"report_date":"2026-12-11","score":86,"newly_learned_count":4,` +
		`"comment":"hello world","next_step":"step two","recommendations":[]}`
	events := collectStream(t, raw, func(s string) []string {
		out := make([]string, 0, len(s))
		for i := 0; i < len(s); i++ {
			out = append(out, s[i:i+1])
		}
		return out
	})
	var comment strings.Builder
	score := -1
	for _, ev := range events {
		switch ev.Type {
		case "score":
			score = ev.Value
		case "comment_delta":
			comment.WriteString(ev.Text)
		}
	}
	if score != 86 || comment.String() != "hello world" {
		t.Fatalf("score=%d comment=%q", score, comment.String())
	}
}

func TestFieldExtractorMissingIDsNoStart(t *testing.T) {
	raw := `{"score":86,"comment":"c","next_step":"n","recommendations":[{"notebook_id":7,"reason":"r"}]}`
	events := collectStream(t, raw, byRune)
	for _, ev := range events {
		if ev.Type == "recommendation_start" {
			t.Fatalf("unexpected start: %+v", ev)
		}
	}
}

func splitEvery(s string, n int) []string {
	out := make([]string, 0, len(s)/n+1)
	for i := 0; i < len(s); i += n {
		end := i + n
		if end > len(s) {
			end = len(s)
		}
		out = append(out, s[i:end])
	}
	return out
}
