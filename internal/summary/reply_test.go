package summary

import (
	"encoding/json"
	"strings"
	"testing"
)

const (
	validComment = "这一轮你记住了不少单词，apple 和 banana 还可以再练一练。"
	validTip     = "谐音阿婆，阿婆爱吃苹果。"
)

type testReplyTip struct {
	Word string `json:"word"`
	Tip  string `json:"tip"`
}

type testReplyBody struct {
	Comment string         `json:"comment"`
	Tips    []testReplyTip `json:"tips"`
}

func replyJSON(t *testing.T, comment string, tips []testReplyTip) string {
	t.Helper()
	if tips == nil {
		tips = []testReplyTip{}
	}
	raw, err := json.Marshal(testReplyBody{Comment: comment, Tips: tips})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestParseReplyRequiresExactCandidateSet(t *testing.T) {
	cands := []TipCandidate{{WordID: 1, Word: "apple"}, {WordID: 2, Word: "banana"}}
	_, err := ParseReply(`{"comment":"这一轮你记住了不少单词，apple 还可以再练一练。","tips":[{"word":"apple","tip":"谐音阿婆，阿婆爱吃苹果。"}]}`, cands)
	if err == nil {
		t.Fatal("missing banana tip must fail")
	}
	ok := `{"comment":"这一轮你记住了不少单词，apple 和 banana 还可以再练一练。","tips":[
		{"word":"APPLE","tip":"谐音阿婆，阿婆爱吃苹果。"},
		{"word":"banana","tip":"拆成 ba-na-na，像三根香蕉排排坐。"}]}`
	rep, err := ParseReply(ok, cands)
	if err != nil || len(rep.Tips) != 2 || rep.Tips[0].Word != "apple" || rep.Tips[1].Word != "banana" {
		t.Fatalf("reply=%+v err=%v", rep, err)
	}
	if rep.Tips[0].Tip != "谐音阿婆，阿婆爱吃苹果。" || rep.Comment != "这一轮你记住了不少单词，apple 和 banana 还可以再练一练。" {
		t.Fatalf("reply=%+v", rep)
	}
}

func TestParseReplyToleratesWrappingAndReorders(t *testing.T) {
	cands := []TipCandidate{{WordID: 1, Word: "apple"}, {WordID: 2, Word: "banana"}}
	raw := "```json\n" + replyJSON(t, validComment, []testReplyTip{
		{Word: "banana", Tip: "拆成 ba-na-na，像三根香蕉排排坐。"},
		{Word: " apple ", Tip: validTip},
	}) + "\n```"
	rep, err := ParseReply(raw, cands)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Tips) != 2 || rep.Tips[0].Word != "apple" || rep.Tips[1].Word != "banana" {
		t.Fatalf("tips must follow candidate order: %+v", rep.Tips)
	}
	if rep.Tips[0].Tip != validTip {
		t.Fatalf("tips[0]=%+v", rep.Tips[0])
	}
}

func TestParseReplyRejectsUnknownWord(t *testing.T) {
	cands := []TipCandidate{{WordID: 1, Word: "apple"}, {WordID: 2, Word: "banana"}}
	raw := replyJSON(t, validComment, []testReplyTip{
		{Word: "apple", Tip: validTip},
		{Word: "cat", Tip: validTip},
	})
	_, err := ParseReply(raw, cands)
	if err == nil || !strings.Contains(err.Error(), "cat") {
		t.Fatalf("unknown word must fail with a useful message, err=%v", err)
	}
}

func TestParseReplyRejectsDuplicateWord(t *testing.T) {
	cands := []TipCandidate{{WordID: 1, Word: "apple"}, {WordID: 2, Word: "banana"}}
	raw := replyJSON(t, validComment, []testReplyTip{
		{Word: "apple", Tip: validTip},
		{Word: "APPLE", Tip: validTip},
		{Word: "banana", Tip: validTip},
	})
	_, err := ParseReply(raw, cands)
	if err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("duplicate word must fail with a useful message, err=%v", err)
	}
}

func TestParseReplyRejectsLengthBounds(t *testing.T) {
	cands := []TipCandidate{{WordID: 1, Word: "apple"}}
	tests := []struct {
		name    string
		comment string
		tip     string
		wantErr bool
	}{
		{name: "comment 19", comment: strings.Repeat("好", 19), tip: validTip, wantErr: true},
		{name: "comment 20", comment: strings.Repeat("好", 20), tip: validTip},
		{name: "comment 90", comment: strings.Repeat("好", 90), tip: validTip},
		{name: "comment 91", comment: strings.Repeat("好", 91), tip: validTip, wantErr: true},
		{name: "tip 7", comment: validComment, tip: strings.Repeat("好", 7), wantErr: true},
		{name: "tip 8", comment: validComment, tip: strings.Repeat("好", 8)},
		{name: "tip 80", comment: validComment, tip: strings.Repeat("好", 80)},
		{name: "tip 81", comment: validComment, tip: strings.Repeat("好", 81), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := replyJSON(t, tt.comment, []testReplyTip{{Word: "apple", Tip: tt.tip}})
			if _, err := ParseReply(raw, cands); (err != nil) != tt.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tt.wantErr)
			}
		})
	}
}

func TestParseReplyEmptyCandidates(t *testing.T) {
	rep, err := ParseReply(replyJSON(t, validComment, nil), nil)
	if err != nil || len(rep.Tips) != 0 {
		t.Fatalf("reply=%+v err=%v", rep, err)
	}
	if rep.Comment != validComment {
		t.Fatalf("comment=%q", rep.Comment)
	}
	raw := replyJSON(t, validComment, []testReplyTip{{Word: "apple", Tip: validTip}})
	if _, err := ParseReply(raw, nil); err == nil {
		t.Fatal("tips must be empty when there are no candidates")
	}
}

func TestParseReplyRejectsInvalidUTF8(t *testing.T) {
	cands := []TipCandidate{{WordID: 1, Word: "apple"}}
	raw := "{\"comment\":\"这一轮你记住了不少单词，apple 还可以再练一练。\",\"tips\":[{\"word\":\"apple\",\"tip\":\"" +
		string([]byte{0xff}) + "\"}]}"
	if _, err := ParseReply(raw, cands); err == nil {
		t.Fatal("invalid UTF-8 must fail")
	}
}

func TestParseReplyRejectsMissingJSON(t *testing.T) {
	if _, err := ParseReply("抱歉，我无法完成这个请求。", nil); err == nil {
		t.Fatal("missing JSON object must fail")
	}
}
