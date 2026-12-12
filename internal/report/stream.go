package report

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// StreamEvent is one server-parsed event; the browser renders these fields
// only and never sees raw model JSON.
type StreamEvent struct {
	Type          string `json:"type"` // score/newly_learned_count/comment_delta/next_step_delta/recommendation_start/reason_delta/reset/ping
	Value         int    `json:"value,omitempty"`
	Text          string `json:"text,omitempty"`
	Index         int    `json:"index,omitempty"`
	Notebook      string `json:"notebook,omitempty"`
	Word          string `json:"word,omitempty"`
	DistinctWords int    `json:"distinct_words,omitempty"`
	RequiredWords int    `json:"required_words,omitempty"`
	Redirect      string `json:"redirect,omitempty"`
	Message       string `json:"message,omitempty"`
	ElapsedS      int    `json:"elapsed_s,omitempty"`
}

type streamRole int

const (
	roleRoot streamRole = iota
	roleRecommendations
	roleRecItem
	roleGeneric
)

type streamFrame struct {
	kind  byte
	role  streamRole
	key   string
	index int
}

type streamState int

const (
	stateValue streamState = iota
	stateKey
	stateColon
	stateCommaOrEnd
	stateDone
)

// FieldExtractor incrementally parses the model's JSON text and emits only
// decoded field values. Structure, field names, and partial strings never
// leave the server.
type FieldExtractor struct {
	candidates map[Key]CandidateWord
	notebooks  map[int64]string
	emit       func(StreamEvent)

	stack []streamFrame
	state streamState

	inString   bool
	strIsKey   bool
	strTarget  string
	strIndex   int
	strBuf     strings.Builder
	escape     bool
	unicodeHex []byte
	pendingHi  rune

	inNumber     bool
	numberBuf    strings.Builder
	numberTarget string

	inLiteral bool

	recIndex    int
	recNotebook *int64
	recWord     *int64
	recStarted  bool
	recReason   []string
}

// NewFieldExtractor builds an extractor for one model response.
func NewFieldExtractor(candidates map[Key]CandidateWord, notebookNames map[int64]string, emit func(StreamEvent)) *FieldExtractor {
	return &FieldExtractor{
		candidates: candidates,
		notebooks:  notebookNames,
		emit:       emit,
		state:      stateValue,
	}
}

// Write feeds one content delta into the parser.
func (e *FieldExtractor) Write(chunk string) {
	for _, r := range chunk {
		e.step(r)
	}
}

// Close ends parsing. It performs no validation; the caller validates the
// full accumulated JSON with ParseResult.
func (e *FieldExtractor) Close() {}

func (e *FieldExtractor) step(r rune) {
	if e.inString {
		e.stringRune(r)
		return
	}
	if e.inNumber {
		if isNumberRune(r) {
			e.numberBuf.WriteRune(r)
			return
		}
		e.finishNumber()
	}
	if e.inLiteral {
		if isLiteralRune(r) {
			return
		}
		e.inLiteral = false
		e.state = stateCommaOrEnd
	}
	e.normalStep(r)
}

func (e *FieldExtractor) normalStep(r rune) {
	switch e.state {
	case stateValue:
		if isJSONSpace(r) {
			return
		}
		e.beginValue(r)
	case stateKey:
		if isJSONSpace(r) {
			return
		}
		if r == '"' {
			e.beginString(true)
			return
		}
		if r == '}' {
			e.closeContainer('}')
		}
	case stateColon:
		if isJSONSpace(r) {
			return
		}
		if r == ':' {
			e.state = stateValue
		}
	case stateCommaOrEnd:
		if isJSONSpace(r) {
			return
		}
		switch r {
		case ',':
			if e.topKind() == '{' {
				e.state = stateKey
			} else {
				e.state = stateValue
			}
		case '}', ']':
			e.closeContainer(byte(r))
		}
	case stateDone:
	}
}

func (e *FieldExtractor) beginValue(r rune) {
	switch {
	case r == '{':
		e.pushObject()
		e.state = stateKey
	case r == '[':
		e.pushArray()
		e.state = stateValue
	case r == '"':
		e.beginString(false)
	case isNumberStart(r):
		e.beginNumber(r)
	case r == 't' || r == 'f' || r == 'n':
		e.inLiteral = true
	case r == ']':
		e.closeContainer(']')
	case r == '}':
		e.closeContainer('}')
	}
}

func (e *FieldExtractor) pushObject() {
	role := roleGeneric
	if len(e.stack) == 0 {
		role = roleRoot
	} else if top := e.top(); top.kind == '[' && top.role == roleRecommendations {
		idx := top.index
		top.index++
		e.recIndex = idx
		e.resetRecItem()
		role = roleRecItem
	}
	e.stack = append(e.stack, streamFrame{kind: '{', role: role})
}

func (e *FieldExtractor) pushArray() {
	role := roleGeneric
	if len(e.stack) == 1 && e.stack[0].role == roleRoot && e.stack[0].key == "recommendations" {
		role = roleRecommendations
	}
	e.stack = append(e.stack, streamFrame{kind: '[', role: role})
}

func (e *FieldExtractor) closeContainer(closing byte) {
	if len(e.stack) == 0 {
		e.state = stateDone
		return
	}
	top := e.stack[len(e.stack)-1]
	if (closing == '}' && top.kind != '{') || (closing == ']' && top.kind != '[') {
		return
	}
	e.stack = e.stack[:len(e.stack)-1]
	if top.kind == '{' && top.role == roleRecItem {
		e.finishRecItem()
	}
	if len(e.stack) == 0 {
		e.state = stateDone
	} else {
		e.state = stateCommaOrEnd
	}
}

func (e *FieldExtractor) beginString(isKey bool) {
	e.inString = true
	e.strIsKey = isKey
	e.strBuf.Reset()
	e.escape = false
	e.unicodeHex = nil
	e.pendingHi = 0
	e.strTarget = ""
	e.strIndex = 0
	if !isKey {
		e.strTarget, e.strIndex = e.valueTarget('"')
	}
}

func (e *FieldExtractor) stringRune(r rune) {
	if e.escape {
		e.escape = false
		switch r {
		case 'u':
			e.unicodeHex = []byte{}
		case '"':
			e.emitStringRune('"')
		case '\\':
			e.emitStringRune('\\')
		case '/':
			e.emitStringRune('/')
		case 'b':
			e.emitStringRune('\b')
		case 'f':
			e.emitStringRune('\f')
		case 'n':
			e.emitStringRune('\n')
		case 'r':
			e.emitStringRune('\r')
		case 't':
			e.emitStringRune('\t')
		default:
			e.emitStringRune(r)
		}
		return
	}
	if e.unicodeHex != nil {
		e.unicodeHex = append(e.unicodeHex, byte(r))
		if len(e.unicodeHex) == 4 {
			e.finishUnicodeEscape()
		}
		return
	}
	switch r {
	case '\\':
		e.escape = true
	case '"':
		e.finishString()
	default:
		e.emitStringRune(r)
	}
}

func (e *FieldExtractor) finishUnicodeEscape() {
	hex := string(e.unicodeHex)
	e.unicodeHex = nil
	code, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		e.emitStringRune(utf8.RuneError)
		return
	}
	r := rune(code)
	switch {
	case r >= 0xD800 && r <= 0xDBFF:
		e.pendingHi = r
	case r >= 0xDC00 && r <= 0xDFFF:
		if e.pendingHi != 0 {
			combined := 0x10000 + (e.pendingHi-0xD800)<<10 + (r - 0xDC00)
			e.pendingHi = 0
			e.emitStringRune(combined)
		}
	default:
		e.pendingHi = 0
		e.emitStringRune(r)
	}
}

func (e *FieldExtractor) emitStringRune(r rune) {
	if e.strIsKey {
		e.strBuf.WriteRune(r)
		return
	}
	if e.strTarget == "" {
		return
	}
	text := string(r)
	switch e.strTarget {
	case "comment":
		e.emitEvent(StreamEvent{Type: "comment_delta", Text: text})
	case "next_step":
		e.emitEvent(StreamEvent{Type: "next_step_delta", Text: text})
	case "reason":
		e.emitReason(text)
	}
}

func (e *FieldExtractor) finishString() {
	e.inString = false
	if e.strIsKey {
		if top := e.top(); top != nil {
			top.key = e.strBuf.String()
		}
		e.state = stateColon
		return
	}
	e.strTarget = ""
	e.state = stateCommaOrEnd
}

func (e *FieldExtractor) beginNumber(first rune) {
	e.inNumber = true
	e.numberBuf.Reset()
	e.numberBuf.WriteRune(first)
	e.numberTarget, _ = e.valueTarget(first)
}

func (e *FieldExtractor) finishNumber() {
	e.inNumber = false
	raw := e.numberBuf.String()
	target := e.numberTarget
	e.numberTarget = ""
	e.state = stateCommaOrEnd
	if target == "" {
		return
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return
	}
	switch target {
	case "score":
		e.emitEvent(StreamEvent{Type: "score", Value: v})
	case "newly_learned_count":
		e.emitEvent(StreamEvent{Type: "newly_learned_count", Value: v})
	case "notebook_id":
		id := int64(v)
		e.recNotebook = &id
		e.maybeStartRecommendation()
	case "word_id":
		id := int64(v)
		e.recWord = &id
		e.maybeStartRecommendation()
	}
}

func (e *FieldExtractor) valueTarget(kind rune) (string, int) {
	top := e.top()
	if top == nil {
		return "", 0
	}
	if len(e.stack) == 1 && top.role == roleRoot {
		switch top.key {
		case "comment":
			if kind == '"' {
				return "comment", 0
			}
		case "next_step", "next_suggestion", "next_step_advice":
			if kind == '"' {
				return "next_step", 0
			}
		case "score":
			if isNumberStart(kind) {
				return "score", 0
			}
		case "newly_learned_count", "new_words_learned", "new_learning_count":
			if isNumberStart(kind) {
				return "newly_learned_count", 0
			}
		}
		return "", 0
	}
	if len(e.stack) == 3 && e.stack[1].role == roleRecommendations && e.stack[2].role == roleRecItem {
		switch top.key {
		case "reason":
			if kind == '"' {
				return "reason", e.recIndex
			}
		case "notebook_id", "word_id":
			if isNumberStart(kind) {
				return top.key, 0
			}
		}
	}
	return "", 0
}

func (e *FieldExtractor) maybeStartRecommendation() {
	if e.recStarted || e.recNotebook == nil || e.recWord == nil {
		return
	}
	key := Key{NotebookID: *e.recNotebook, WordID: *e.recWord}
	cand, ok := e.candidates[key]
	ev := StreamEvent{Type: "recommendation_start", Index: e.recIndex}
	if ok {
		ev.Word = cand.Word
		ev.Notebook = e.notebooks[cand.NotebookID]
	}
	e.recStarted = true
	e.emitEvent(ev)
	for _, text := range e.recReason {
		e.emitEvent(StreamEvent{Type: "reason_delta", Text: text, Index: e.recIndex})
	}
	e.recReason = nil
}

func (e *FieldExtractor) emitReason(text string) {
	if e.recStarted {
		e.emitEvent(StreamEvent{Type: "reason_delta", Text: text, Index: e.recIndex})
		return
	}
	e.recReason = append(e.recReason, text)
}

func (e *FieldExtractor) resetRecItem() {
	e.recNotebook = nil
	e.recWord = nil
	e.recStarted = false
	e.recReason = nil
}

func (e *FieldExtractor) finishRecItem() { e.resetRecItem() }

func (e *FieldExtractor) top() *streamFrame {
	if len(e.stack) == 0 {
		return nil
	}
	return &e.stack[len(e.stack)-1]
}

func (e *FieldExtractor) topKind() byte {
	if top := e.top(); top != nil {
		return top.kind
	}
	return 0
}

func (e *FieldExtractor) emitEvent(ev StreamEvent) {
	if e.emit != nil {
		e.emit(ev)
	}
}

func isJSONSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r'
}

func isNumberStart(r rune) bool {
	return r == '-' || (r >= '0' && r <= '9')
}

func isNumberRune(r rune) bool {
	return isNumberStart(r) || r == '.' || r == 'e' || r == 'E' || r == '+'
}

func isLiteralRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}
