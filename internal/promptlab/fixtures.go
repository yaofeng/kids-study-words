// Package promptlab renders the production round-summary and daily-report
// prompts from fixed datasets so prompt versions can be evaluated offline
// without a database or a live round.
package promptlab

import "sort"

// RoundAnswer is one answered card in a round dataset.
type RoundAnswer struct {
	Word  string
	Known bool
}

// DailyAnswer is one answer in a daily report dataset.
type DailyAnswer struct {
	Notebook, Word string
	Known          bool
}

// Dataset is one fixed evaluation scenario. Round drives the round-summary
// prompt; Daily drives the daily-report memory-tip prompt.
type Dataset struct {
	Key, Title, Notebook string
	Round                []RoundAnswer
	Daily                []DailyAnswer
}

// WordDetail carries the dictionary facts production prompts render next to a
// word: phonetic, Chinese translation and English definition.
type WordDetail struct {
	Phonetic    string
	Translation string
	Definition  string
}

// Notebook names used by the fixed datasets.
const (
	notebookBasics  = "入门单词"
	notebookCore    = "核心词汇"
	notebookMixed   = "综合练习"
	notebookLarge   = "大词库"
	notebookAnimals = "动物"
	notebookFood    = "食物"
	notebookDaily   = "日常"
	notebookGeneral = "综合词汇"
	notebookPhonics = "自然拼读"
	notebookLife    = "生活用语"
)

// roundSpec says one word was answered known times correctly and wrong times
// incorrectly in a round.
type roundSpec struct {
	word         string
	known, wrong int
}

// dailySpec says one word was answered known times correctly and wrong times
// incorrectly in one notebook during the report day.
type dailySpec struct {
	notebook     string
	word         string
	known, wrong int
}

// dailyKey identifies one word inside one notebook.
type dailyKey struct {
	Notebook, Word string
}

// roundAnswers expands per-word counts into the flat answer list a round log
// would contain.
func roundAnswers(specs ...roundSpec) []RoundAnswer {
	out := make([]RoundAnswer, 0)
	for _, spec := range specs {
		for i := 0; i < spec.known; i++ {
			out = append(out, RoundAnswer{Word: spec.word, Known: true})
		}
		for i := 0; i < spec.wrong; i++ {
			out = append(out, RoundAnswer{Word: spec.word, Known: false})
		}
	}
	return out
}

// dailyAnswers expands per-word counts into the flat answer list a report day
// would contain.
func dailyAnswers(specs ...dailySpec) []DailyAnswer {
	out := make([]DailyAnswer, 0)
	for _, spec := range specs {
		for i := 0; i < spec.known; i++ {
			out = append(out, DailyAnswer{Notebook: spec.notebook, Word: spec.word, Known: true})
		}
		for i := 0; i < spec.wrong; i++ {
			out = append(out, DailyAnswer{Notebook: spec.notebook, Word: spec.word, Known: false})
		}
	}
	return out
}

// Datasets returns the four fixed evaluation scenarios in document order.
// The counts are the contract of the evaluation set:
//
//   - all-correct: round 8 words / 12 answers all known; daily 12 words /
//     20 answers all known, so there are no tips.
//   - repeat-wrong: round 5 words / 14 answers with apple 5 appearances 4
//     wrong, banana 3 appearances 2 wrong and one further word wrong once
//     (the fallback slot); daily 8 words / 22 answers with apple wrong 5 and
//     banana wrong 2.
//   - scattered: round 10 words / 18 answers with 3 wrong words each wrong
//     1-2 times; daily 3 notebooks / 25 answers with 8 wrong words spread
//     across them.
//   - large: round 20 words / 60 answers with 8 wrong words; daily 30 words /
//     80 answers with 20 wrong words.
func Datasets() []Dataset {
	return []Dataset{
		{
			Key:      "all-correct",
			Title:    "全部答对",
			Notebook: notebookBasics,
			Round: roundAnswers(
				roundSpec{word: "apple", known: 2},
				roundSpec{word: "banana", known: 2},
				roundSpec{word: "cat", known: 2},
				roundSpec{word: "dog", known: 2},
				roundSpec{word: "elephant", known: 1},
				roundSpec{word: "fish", known: 1},
				roundSpec{word: "grape", known: 1},
				roundSpec{word: "horse", known: 1},
			),
			Daily: dailyAnswers(
				dailySpec{notebook: notebookBasics, word: "apple", known: 2},
				dailySpec{notebook: notebookBasics, word: "banana", known: 2},
				dailySpec{notebook: notebookBasics, word: "cat", known: 2},
				dailySpec{notebook: notebookBasics, word: "dog", known: 2},
				dailySpec{notebook: notebookBasics, word: "elephant", known: 2},
				dailySpec{notebook: notebookBasics, word: "fish", known: 2},
				dailySpec{notebook: notebookBasics, word: "grape", known: 2},
				dailySpec{notebook: notebookBasics, word: "horse", known: 2},
				dailySpec{notebook: notebookBasics, word: "ice", known: 1},
				dailySpec{notebook: notebookBasics, word: "juice", known: 1},
				dailySpec{notebook: notebookBasics, word: "kite", known: 1},
				dailySpec{notebook: notebookBasics, word: "lion", known: 1},
			),
		},
		{
			Key:      "repeat-wrong",
			Title:    "同一个词反复错",
			Notebook: notebookCore,
			Round: roundAnswers(
				roundSpec{word: "apple", known: 1, wrong: 4},
				roundSpec{word: "banana", known: 1, wrong: 2},
				roundSpec{word: "cherry", known: 2, wrong: 1},
				roundSpec{word: "dog", known: 2},
				roundSpec{word: "egg", known: 1},
			),
			Daily: dailyAnswers(
				dailySpec{notebook: notebookCore, word: "apple", known: 2, wrong: 5},
				dailySpec{notebook: notebookCore, word: "banana", known: 2, wrong: 2},
				dailySpec{notebook: notebookCore, word: "cat", known: 2},
				dailySpec{notebook: notebookCore, word: "dog", known: 2},
				dailySpec{notebook: notebookCore, word: "egg", known: 2},
				dailySpec{notebook: notebookCore, word: "fish", known: 2},
				dailySpec{notebook: notebookCore, word: "grape", known: 2},
				dailySpec{notebook: notebookCore, word: "horse", known: 1},
			),
		},
		{
			Key:      "scattered",
			Title:    "错词分散",
			Notebook: notebookMixed,
			Round: roundAnswers(
				roundSpec{word: "apple", known: 2},
				roundSpec{word: "banana", known: 2},
				roundSpec{word: "cherry", known: 1, wrong: 2},
				roundSpec{word: "dog", known: 1, wrong: 1},
				roundSpec{word: "egg", known: 1, wrong: 1},
				roundSpec{word: "fish", known: 2},
				roundSpec{word: "grape", known: 2},
				roundSpec{word: "horse", known: 1},
				roundSpec{word: "ice", known: 1},
				roundSpec{word: "juice", known: 1},
			),
			Daily: dailyAnswers(
				dailySpec{notebook: notebookAnimals, word: "cat", known: 1, wrong: 2},
				dailySpec{notebook: notebookAnimals, word: "dog", known: 1, wrong: 1},
				dailySpec{notebook: notebookAnimals, word: "bird", known: 1, wrong: 1},
				dailySpec{notebook: notebookAnimals, word: "fish", known: 2},
				dailySpec{notebook: notebookFood, word: "apple", known: 1, wrong: 2},
				dailySpec{notebook: notebookFood, word: "banana", known: 1, wrong: 1},
				dailySpec{notebook: notebookFood, word: "bread", known: 1, wrong: 1},
				dailySpec{notebook: notebookFood, word: "egg", known: 2},
				dailySpec{notebook: notebookDaily, word: "book", known: 1, wrong: 2},
				dailySpec{notebook: notebookDaily, word: "chair", known: 1, wrong: 1},
				dailySpec{notebook: notebookDaily, word: "milk", known: 1},
				dailySpec{notebook: notebookDaily, word: "desk", known: 1},
			),
		},
		{
			Key:      "large",
			Title:    "大题量",
			Notebook: notebookLarge,
			Round: roundAnswers(
				roundSpec{word: "apple", known: 2, wrong: 3},
				roundSpec{word: "banana", known: 2, wrong: 2},
				roundSpec{word: "cherry", known: 2, wrong: 2},
				roundSpec{word: "dog", known: 1, wrong: 2},
				roundSpec{word: "egg", known: 2, wrong: 1},
				roundSpec{word: "fish", known: 2, wrong: 1},
				roundSpec{word: "grape", known: 1, wrong: 1},
				roundSpec{word: "horse", known: 1, wrong: 1},
				roundSpec{word: "ice", known: 3},
				roundSpec{word: "juice", known: 3},
				roundSpec{word: "kite", known: 3},
				roundSpec{word: "lion", known: 3},
				roundSpec{word: "monkey", known: 3},
				roundSpec{word: "nest", known: 3},
				roundSpec{word: "orange", known: 3},
				roundSpec{word: "panda", known: 3},
				roundSpec{word: "queen", known: 3},
				roundSpec{word: "rabbit", known: 3},
				roundSpec{word: "snake", known: 2},
				roundSpec{word: "tiger", known: 2},
			),
			Daily: dailyAnswers(
				dailySpec{notebook: notebookGeneral, word: "apple", known: 1, wrong: 2},
				dailySpec{notebook: notebookGeneral, word: "banana", known: 1, wrong: 2},
				dailySpec{notebook: notebookGeneral, word: "cherry", known: 1, wrong: 2},
				dailySpec{notebook: notebookGeneral, word: "dog", known: 1, wrong: 2},
				dailySpec{notebook: notebookGeneral, word: "egg", known: 1, wrong: 2},
				dailySpec{notebook: notebookGeneral, word: "fish", known: 1, wrong: 1},
				dailySpec{notebook: notebookGeneral, word: "grape", known: 1, wrong: 1},
				dailySpec{notebook: notebookGeneral, word: "horse", known: 1, wrong: 1},
				dailySpec{notebook: notebookGeneral, word: "ice", known: 1, wrong: 1},
				dailySpec{notebook: notebookGeneral, word: "juice", known: 1, wrong: 1},
				dailySpec{notebook: notebookGeneral, word: "umbrella", known: 3},
				dailySpec{notebook: notebookGeneral, word: "violin", known: 3},
				dailySpec{notebook: notebookGeneral, word: "water", known: 3},
				dailySpec{notebook: notebookPhonics, word: "kite", known: 1, wrong: 2},
				dailySpec{notebook: notebookPhonics, word: "lion", known: 1, wrong: 2},
				dailySpec{notebook: notebookPhonics, word: "monkey", known: 1, wrong: 2},
				dailySpec{notebook: notebookPhonics, word: "nest", known: 1, wrong: 1},
				dailySpec{notebook: notebookPhonics, word: "orange", known: 1, wrong: 1},
				dailySpec{notebook: notebookPhonics, word: "box", known: 3},
				dailySpec{notebook: notebookPhonics, word: "yellow", known: 3},
				dailySpec{notebook: notebookPhonics, word: "zebra", known: 3},
				dailySpec{notebook: notebookPhonics, word: "mountain", known: 3},
				dailySpec{notebook: notebookLife, word: "panda", known: 1, wrong: 2},
				dailySpec{notebook: notebookLife, word: "queen", known: 1, wrong: 2},
				dailySpec{notebook: notebookLife, word: "rabbit", known: 1, wrong: 1},
				dailySpec{notebook: notebookLife, word: "snake", known: 1, wrong: 1},
				dailySpec{notebook: notebookLife, word: "tiger", known: 1, wrong: 1},
				dailySpec{notebook: notebookLife, word: "river", known: 3},
				dailySpec{notebook: notebookLife, word: "school", known: 3},
				dailySpec{notebook: notebookLife, word: "friend", known: 3},
			),
		},
	}
}

// wordDetails is the dictionary data every fixture word is rendered with.
var wordDetails = map[string]WordDetail{
	"apple":    {Phonetic: "ˈæpəl", Translation: "苹果", Definition: "a round fruit with red or green skin and firm white flesh"},
	"banana":   {Phonetic: "bəˈnɑːnə", Translation: "香蕉", Definition: "a long curved fruit with a yellow skin"},
	"cat":      {Phonetic: "kæt", Translation: "猫", Definition: "a small animal with soft fur that people keep as a pet"},
	"dog":      {Phonetic: "dɒɡ", Translation: "狗", Definition: "a common animal with four legs, kept as a pet or to guard buildings"},
	"elephant": {Phonetic: "ˈelɪfənt", Translation: "大象", Definition: "a very large grey animal with a long trunk"},
	"fish":     {Phonetic: "fɪʃ", Translation: "鱼", Definition: "an animal that lives in water and swims with fins"},
	"grape":    {Phonetic: "ɡreɪp", Translation: "葡萄", Definition: "a small round fruit that grows in bunches"},
	"horse":    {Phonetic: "hɔːs", Translation: "马", Definition: "a large animal with four legs that people ride"},
	"ice":      {Phonetic: "aɪs", Translation: "冰", Definition: "water that has frozen and become solid"},
	"juice":    {Phonetic: "dʒuːs", Translation: "果汁", Definition: "the liquid that comes from fruit or vegetables"},
	"kite":     {Phonetic: "kaɪt", Translation: "风筝", Definition: "a light frame covered with cloth or paper that flies in the wind"},
	"lion":     {Phonetic: "ˈlaɪən", Translation: "狮子", Definition: "a large wild cat with yellow fur"},
	"cherry":   {Phonetic: "ˈtʃeri", Translation: "樱桃", Definition: "a small round red fruit with a stone inside"},
	"egg":      {Phonetic: "eɡ", Translation: "鸡蛋", Definition: "a round white or brown object laid by a bird"},
	"bird":     {Phonetic: "bɜːd", Translation: "鸟", Definition: "an animal with feathers and wings that can usually fly"},
	"bread":    {Phonetic: "bred", Translation: "面包", Definition: "a food made from flour and baked in an oven"},
	"book":     {Phonetic: "bʊk", Translation: "书", Definition: "a set of printed pages held together in a cover"},
	"chair":    {Phonetic: "tʃeə", Translation: "椅子", Definition: "a seat with a back for one person"},
	"milk":     {Phonetic: "mɪlk", Translation: "牛奶", Definition: "a white liquid produced by cows for their young"},
	"desk":     {Phonetic: "desk", Translation: "书桌", Definition: "a table with a flat top used for writing or working"},
	"monkey":   {Phonetic: "ˈmʌŋki", Translation: "猴子", Definition: "a small animal with a long tail that climbs trees"},
	"nest":     {Phonetic: "nest", Translation: "鸟巢", Definition: "a home built by a bird for its eggs"},
	"orange":   {Phonetic: "ˈɒrɪndʒ", Translation: "橙子", Definition: "a round fruit with thick orange skin"},
	"panda":    {Phonetic: "ˈpændə", Translation: "熊猫", Definition: "a large black and white animal from China"},
	"queen":    {Phonetic: "kwiːn", Translation: "女王", Definition: "a female ruler of a country"},
	"rabbit":   {Phonetic: "ˈræbɪt", Translation: "兔子", Definition: "a small animal with long ears that lives in holes"},
	"snake":    {Phonetic: "sneɪk", Translation: "蛇", Definition: "a long thin animal with no legs"},
	"tiger":    {Phonetic: "ˈtaɪɡə", Translation: "老虎", Definition: "a large wild cat with orange fur and black stripes"},
	"umbrella": {Phonetic: "ʌmˈbrelə", Translation: "雨伞", Definition: "a folding object you hold over your head to keep off rain"},
	"violin":   {Phonetic: "ˌvaɪəˈlɪn", Translation: "小提琴", Definition: "a small wooden musical instrument played with a bow"},
	"water":    {Phonetic: "ˈwɔːtə", Translation: "水", Definition: "a clear liquid that people and animals drink"},
	"box":      {Phonetic: "bɒks", Translation: "盒子", Definition: "a container with straight sides and a flat base"},
	"yellow":   {Phonetic: "ˈjeləʊ", Translation: "黄色", Definition: "the colour of lemons and the sun"},
	"zebra":    {Phonetic: "ˈziːbrə", Translation: "斑马", Definition: "an African animal like a horse with black and white stripes"},
	"mountain": {Phonetic: "ˈmaʊntɪn", Translation: "山", Definition: "a very high hill with steep sides"},
	"river":    {Phonetic: "ˈrɪvə", Translation: "河流", Definition: "a long natural stream of water flowing to the sea"},
	"school":   {Phonetic: "skuːl", Translation: "学校", Definition: "a place where children go to learn"},
	"friend":   {Phonetic: "frend", Translation: "朋友", Definition: "a person you like and enjoy spending time with"},
}

// wordIDs assigns a stable positive id to every fixture word, independent of
// map iteration order.
var wordIDs = buildWordIDs()

// notebookIDs assigns a stable positive id to every notebook the datasets use.
var notebookIDs = buildNotebookIDs()

func buildWordIDs() map[string]int64 {
	words := make([]string, 0, len(wordDetails))
	for word := range wordDetails {
		words = append(words, word)
	}
	sort.Strings(words)
	ids := make(map[string]int64, len(words))
	for i, word := range words {
		ids[word] = int64(i + 1)
	}
	return ids
}

func buildNotebookIDs() map[string]int64 {
	seen := make(map[string]bool)
	var names []string
	for _, ds := range Datasets() {
		for _, name := range append([]string{ds.Notebook}, dailyNotebookNames(ds)...) {
			if seen[name] {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
	}
	sort.Strings(names)
	ids := make(map[string]int64, len(names))
	for i, name := range names {
		ids[name] = int64(i + 1)
	}
	return ids
}

// wordID returns the stable id of a fixture word, or 0 when the fixtures and
// wordDetails disagree.
func wordID(word string) int64 {
	return wordIDs[word]
}

// notebookID returns the stable id of a fixture notebook, or 0 when a dataset
// uses a name the notebook list does not know.
func notebookID(name string) int64 {
	return notebookIDs[name]
}

// dailyNotebookNames returns the notebooks a dataset's daily answers use, in
// first-appearance order.
func dailyNotebookNames(ds Dataset) []string {
	seen := make(map[string]bool)
	var out []string
	for _, answer := range ds.Daily {
		if seen[answer.Notebook] {
			continue
		}
		seen[answer.Notebook] = true
		out = append(out, answer.Notebook)
	}
	return out
}
