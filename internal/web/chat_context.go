package web

// ChatContextView is the page context label shown in the assistant panel. The
// client submits only Kind and ID; the server rebuilds the label.
type ChatContextView struct {
	Kind  string
	ID    int64
	Label string
}

var (
	lookupChatSuggestions   = []string{"用这个词造句", "考考我"}
	notebookChatSuggestions = []string{
		"考考我",
		"帮我看看这个生词本里哪些词不熟",
		"用这个生词本里的词造句",
	}
	wordChatSuggestions   = []string{"用这个词造句", "考考我", "这个词怎么记？"}
	reportChatSuggestions = []string{
		"帮我看看最近哪些词不熟",
		"分析一下我最近的学习情况",
	}
)
