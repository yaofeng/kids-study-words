package assets

import (
	"os"
	"strings"
	"testing"
)

func readInputCSS(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("static/input.css")
	if err != nil {
		t.Fatalf("read input.css: %v", err)
	}
	return string(data)
}

func ruleBlock(css, selector string) string {
	marker := selector + " {"
	start := strings.Index(css, marker)
	if start < 0 {
		return ""
	}
	start += len(marker)
	end := strings.Index(css[start:], "}")
	if end < 0 {
		return ""
	}
	return css[start : start+end]
}

func TestGlassContract(t *testing.T) {
	data, err := os.ReadFile("static/input.css")
	if err != nil {
		t.Fatalf("read input.css: %v", err)
	}
	css := string(data)

	for _, want := range []string{
		"backdrop-filter",
		"@supports not",
		"prefers-reduced-transparency",
		"prefers-reduced-motion",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("input.css is missing %q", want)
		}
	}

	for _, selector := range []string{".card", ".record-row"} {
		if strings.Contains(ruleBlock(css, selector), "backdrop-filter") {
			t.Errorf("%s must stay blur-free for long-list performance", selector)
		}
	}

	for _, selector := range []string{".app-nav", ".input", ".auth-card"} {
		if !strings.Contains(ruleBlock(css, selector), "backdrop-filter") {
			t.Errorf("%s should use backdrop-filter", selector)
		}
	}
}

func TestIconsAreInlineSVG(t *testing.T) {
	partials, err := os.ReadFile("templates/partials.html")
	if err != nil {
		t.Fatalf("read partials.html: %v", err)
	}
	notebooks, err := os.ReadFile("templates/notebooks.html")
	if err != nil {
		t.Fatalf("read notebooks.html: %v", err)
	}

	for _, emoji := range []string{"🔎", "📒", "🃏", "📅", "⚙️", "⏱"} {
		if strings.Contains(string(partials), emoji) {
			t.Errorf("partials.html still uses the emoji %q; icons must be inline SVG", emoji)
		}
	}
	if strings.Contains(string(notebooks), "⚙️") {
		t.Error("notebooks.html still uses the gear emoji; use the inline SVG icon")
	}

	for _, name := range []string{
		"icon_search", "icon_book", "icon_cards", "icon_calendar", "icon_report", "icon_settings", "icon_timer",
	} {
		if !strings.Contains(string(partials), `{{define "`+name+`"}}`) {
			t.Errorf("partials.html is missing the %s SVG template", name)
		}
	}

	if got := strings.Count(string(partials), `class="nav-icon"`); got != 4 {
		t.Errorf("nav should use 4 inline SVG icons, got %d", got)
	}
	if !strings.Contains(string(partials), `href="/reports"`) {
		t.Error("nav should link to /reports")
	}
	if strings.Contains(string(partials), `href="/recall"`) || strings.Contains(string(partials), `href="/records"`) {
		t.Error("nav must not link to /recall or /records")
	}
	if !strings.Contains(string(notebooks), `{{template "icon_settings"}}`) {
		t.Error("the notebook settings button should use the inline SVG icon")
	}
}

func TestNavReportSlot(t *testing.T) {
	data, err := os.ReadFile("static/input.css")
	if err != nil {
		t.Fatalf("read input.css: %v", err)
	}
	css := string(data)
	for _, want := range []string{
		`[data-active="reports"]`,
		"/ 4",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("input.css is missing %q", want)
		}
	}
	for _, forbidden := range []string{`[data-active="recall"]`, `[data-active="records"]`} {
		if strings.Contains(css, forbidden) {
			t.Errorf("input.css still contains %q", forbidden)
		}
	}
	if !strings.Contains(ruleBlock(css, `.app-nav[data-active="reports"] .nav-droplet`), "--droplet-i: 2") {
		t.Error("reports must sit at nav slot 2")
	}
	if !strings.Contains(ruleBlock(css, `.app-nav[data-active="settings"] .nav-droplet`), "--droplet-i: 3") {
		t.Error("settings must sit at nav slot 3")
	}
}

func TestNegativeButtonsAreCoralGlass(t *testing.T) {
	data, err := os.ReadFile("static/input.css")
	if err != nil {
		t.Fatalf("read input.css: %v", err)
	}
	css := string(data)

	for _, selector := range []string{".btn-danger", ".btn-unknown"} {
		block := ruleBlock(css, selector)
		if block == "" {
			t.Errorf("input.css is missing the %s rule", selector)
			continue
		}
		if !strings.Contains(block, "rgba(255, 138, 115") {
			t.Errorf("%s should use a translucent coral fill, not a solid slab", selector)
		}
		if !strings.Contains(block, "#A93A22") {
			t.Errorf("%s should use coral-dark text for contrast", selector)
		}
		if strings.Contains(block, "background: #FF8A73") {
			t.Errorf("%s still uses the solid coral background", selector)
		}
	}
}

func TestStarsUseFlatGlassColors(t *testing.T) {
	data, err := os.ReadFile("static/input.css")
	if err != nil {
		t.Fatalf("read input.css: %v", err)
	}
	css := string(data)

	for _, selector := range []string{".star-full::before", ".star-empty::before", ".star-half::before"} {
		block := ruleBlock(css, selector)
		if block == "" {
			t.Errorf("input.css is missing the %s rule", selector)
			continue
		}
		if strings.Contains(block, "-webkit-text-stroke") {
			t.Errorf("%s still carries the old ink sticker outline", selector)
		}
	}
	if !strings.Contains(ruleBlock(css, ".star-empty::before"), "#a9dcff") {
		t.Error("empty stars should use the soft blue token, not the old gray")
	}
	if !strings.Contains(ruleBlock(css, ".star-half::before"), "#a9dcff") {
		t.Error("half stars should use the soft blue token, not the old gray")
	}
}

func TestViewportCoversSafeArea(t *testing.T) {
	layout, err := os.ReadFile("templates/layout.html")
	if err != nil {
		t.Fatalf("read layout.html: %v", err)
	}
	if !strings.Contains(string(layout), "viewport-fit=cover") {
		t.Error("layout.html must opt into the safe-area insets with viewport-fit=cover")
	}

	data, err := os.ReadFile("static/input.css")
	if err != nil {
		t.Fatalf("read input.css: %v", err)
	}
	main := ruleBlock(string(data), ".app-main")
	for _, want := range []string{
		"safe-area-inset-top",
		"safe-area-inset-left",
		"safe-area-inset-right",
		"safe-area-inset-bottom",
	} {
		if !strings.Contains(main, want) {
			t.Errorf(".app-main should pad for %s", want)
		}
	}
}

func TestButtonPressUsesScale(t *testing.T) {
	data, err := os.ReadFile("static/input.css")
	if err != nil {
		t.Fatalf("read input.css: %v", err)
	}
	css := string(data)

	active := ruleBlock(css, ".btn:active")
	if !strings.Contains(active, "scale(.98)") {
		t.Error(".btn:active should use a slight scale, per the glass spec")
	}
	if strings.Contains(active, "translate") {
		t.Error(".btn:active still uses the old sticker displacement")
	}

	marker := "@media (prefers-reduced-motion: reduce)"
	idx := strings.Index(css, marker)
	if idx < 0 {
		t.Fatal("input.css is missing the reduced-motion guard")
	}
	guard := css[idx:]
	if len(guard) > 240 {
		guard = guard[:240]
	}
	if !strings.Contains(guard, "transform: none") {
		t.Error("reduced motion should cancel the button press transform")
	}
}

func TestNavHitAreasAndSafeArea(t *testing.T) {
	data, err := os.ReadFile("static/input.css")
	if err != nil {
		t.Fatalf("read input.css: %v", err)
	}
	css := string(data)

	for _, want := range []string{
		"env(safe-area-inset-bottom)",
		"pointer: coarse",
		"min-height: 44px",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("input.css is missing %q", want)
		}
	}

	if !strings.Contains(ruleBlock(css, ".app-nav"), "backdrop-filter") {
		t.Error(".app-nav should use backdrop-filter")
	}
}

func TestNotebookCardOverlayLayering(t *testing.T) {
	css := readInputCSS(t)
	link := ruleBlock(css, ".notebook-link::after")
	if !strings.Contains(link, "position: absolute") || !strings.Contains(link, "inset: 0") {
		t.Fatal(".notebook-link::after must cover the entire card")
	}
	if !strings.Contains(ruleBlock(css, ".notebook-card .notebook-foot"), "z-index: 2") ||
		!strings.Contains(ruleBlock(css, ".notebook-card .notebook-settings"), "z-index: 2") {
		t.Fatal("internal controls must sit above the overlay link")
	}
}

func TestReportListLinkFillsCard(t *testing.T) {
	if !strings.Contains(ruleBlock(readInputCSS(t), ".report-list-link"), "display: block") {
		t.Fatal(".report-list-link must fill the card")
	}
}

func TestReportListLinkCoversWholeCard(t *testing.T) {
	css := readInputCSS(t)
	link := ruleBlock(css, ".report-list-link")
	if !strings.Contains(link, "display: block") || !strings.Contains(link, "padding: 1rem 1.25rem") {
		t.Fatal(".report-list-link must cover the card including its padding")
	}
	if item := ruleBlock(css, ".report-list-item"); !strings.Contains(item, "padding: 0") {
		t.Fatal(".report-list-item must not keep padding outside the link")
	}
}

func TestReportListSecondaryTextStyle(t *testing.T) {
	css := readInputCSS(t)
	if hover := ruleBlock(css, ".report-list-link:hover"); strings.Contains(hover, "text-decoration: underline") {
		t.Fatalf("report cards must not underline on hover: %q", hover)
	}
	when := ruleBlock(css, ".report-list-when")
	meta := ruleBlock(css, ".report-list-meta")
	if !strings.Contains(meta, "margin-top") || !strings.Contains(meta, "font-weight") || !strings.Contains(meta, "color") {
		t.Fatalf(".report-list-meta must define the unified secondary text style: %q", meta)
	}
	if strings.Contains(meta, "font-weight: 800") || strings.Contains(meta, "#1e2d42") {
		t.Fatalf("secondary text must be distinct from the date title: %q", meta)
	}
	if !strings.Contains(when, "font-weight: 800") || !strings.Contains(when, "#1e2d42") {
		t.Fatalf("date title style changed unexpectedly: %q", when)
	}
}

func mediaBlock(css, query string) string {
	start := strings.Index(css, query)
	if start < 0 {
		return ""
	}
	open := strings.Index(css[start:], "{")
	if open < 0 {
		return ""
	}
	open += start
	depth := 0
	for i := open; i < len(css); i++ {
		switch css[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return css[open : i+1]
			}
		}
	}
	return ""
}

func TestRecallStartResponsiveOptions(t *testing.T) {
	html, err := os.ReadFile("templates/recall_start.html")
	if err != nil {
		t.Fatal(err)
	}
	markup := string(html)
	if got := strings.Count(markup, "scope-option-detail"); got != 2 {
		t.Fatalf("both recall mode options need scope-option-detail, got %d", got)
	}
	if !strings.Contains(markup, `class="scope-range-label">低于</span>`) ||
		!strings.Contains(markup, `class="scope-range-label">的单词</span>`) {
		t.Fatalf("range option should wrap its prefix/suffix labels:\n%s", markup)
	}

	css := readInputCSS(t)
	media := mediaBlock(css, "@media (max-width: 639px)")
	if media == "" {
		t.Fatal("input.css is missing the small-screen recall option rules")
	}
	for _, want := range []string{
		".scope-option-detail .scope-name",
		"flex: 1 1 calc(100% - 2.25rem)",
		".scope-option-detail .scope-count",
		"flex: 1 1 100%",
		"margin-left: 2rem",
	} {
		if !strings.Contains(media, want) {
			t.Fatalf("small-screen media block missing %q:\n%s", want, media)
		}
	}
	name := ruleBlock(css, ".scope-name")
	if !strings.Contains(name, "min-width: 0") {
		t.Fatalf(".scope-name must be shrinkable: %q", name)
	}
	sel := ruleBlock(css, ".scope-select")
	if !strings.Contains(sel, "flex: 1 1 7rem") || !strings.Contains(sel, "min-width: 6.5rem") ||
		!strings.Contains(sel, "max-width: 100%") {
		t.Fatalf(".scope-select must wrap gracefully: %q", sel)
	}
}

func TestChatTouchTargetsMeetMinimum(t *testing.T) {
	css := readInputCSS(t)
	open := ruleBlock(css, ".chat-history-open")
	if !strings.Contains(open, "min-height: 44px") {
		t.Fatalf(".chat-history-open must be at least 44px tall: %q", open)
	}
	icon := ruleBlock(css, ".chat-icon-btn")
	if !strings.Contains(icon, "width: 44px") || !strings.Contains(icon, "height: 44px") {
		t.Fatalf(".chat-icon-btn must be 44x44: %q", icon)
	}
	input := ruleBlock(css, ".chat-input")
	if !strings.Contains(input, "padding-right: 3.25rem") || !strings.Contains(input, "min-height: 56px") {
		t.Fatalf(".chat-input must leave room for the 44px icon button: %q", input)
	}
}

func TestRecallStartNarrowSelectFitsLabel(t *testing.T) {
	css := readInputCSS(t)
	narrow := mediaBlock(css, "@media (max-width: 360px)")
	if narrow == "" {
		t.Fatal("input.css is missing the ≤360px recall range rules")
	}
	for _, want := range []string{
		".scope-select",
		"flex: 1 1 100%",
		"width: 100%",
		"min-width: 0",
		"padding-left: .25rem",
		"padding-right: .25rem",
	} {
		if !strings.Contains(narrow, want) {
			t.Fatalf("≤360px media block missing %q:\n%s", want, narrow)
		}
	}
}
