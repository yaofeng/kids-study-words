// Command promptlab renders the round-summary and daily-report memory-tip
// prompts against the four fixed datasets and, unless -dry-run is set, asks an
// OpenAI-compatible model to answer them. It is an offline prompt-evaluation
// tool: every prompt it renders comes from the production rendering code.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/yaofeng/kids-study-words/internal/ai"
	"github.com/yaofeng/kids-study-words/internal/promptlab"
	"github.com/yaofeng/kids-study-words/internal/report"
	"github.com/yaofeng/kids-study-words/internal/summary"
)

// temperature is the evaluation sampling temperature. It matches the
// production round-summary call so the comparison stays meaningful.
const temperature = 0.7

const modelTimeout = 2 * time.Minute

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "promptlab:", err)
		os.Exit(1)
	}
}

func run() error {
	mode := flag.String("mode", "all", "要渲染的部分：all、round 或 daily")
	dataset := flag.String("dataset", "all", "数据集 key，或用 all 渲染全部")
	out := flag.String("out", "", "输出 markdown 文件路径")
	dryRun := flag.Bool("dry-run", false, "只渲染提示词，不调用模型")
	baseURL := flag.String("base-url", os.Getenv("AI_BASE_URL"), "OpenAI 兼容接口地址（默认读 AI_BASE_URL）")
	apiKey := flag.String("api-key", os.Getenv("AI_API_KEY"), "接口密钥（默认读 AI_API_KEY）")
	model := flag.String("model", os.Getenv("AI_MODEL"), "模型名（默认读 AI_MODEL）")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(),
			"用法: promptlab -mode=all|round|daily -dataset=all|<key> -out=<path> [-dry-run]")
		flag.PrintDefaults()
	}
	flag.Parse()

	if err := validateMode(*mode); err != nil {
		return err
	}
	datasets, err := selectDatasets(*dataset)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*out) == "" {
		return errors.New("需要 -out 指定输出文件")
	}

	var client *ai.Client
	if !*dryRun {
		if missing := missingModelConfig(*baseURL, *apiKey, *model); len(missing) > 0 {
			return fmt.Errorf("模型未配置，缺少 %s（可用 -base-url/-api-key/-model 或 AI_BASE_URL/AI_API_KEY/AI_MODEL）",
				strings.Join(missing, "、"))
		}
		client = ai.New(*baseURL, *apiKey, *model, modelTimeout)
	}

	document, err := buildDocument(context.Background(), datasets, *mode, *dryRun, client)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, []byte(document), 0o644); err != nil {
		return fmt.Errorf("写入 %s: %w", *out, err)
	}
	fmt.Fprintf(os.Stderr, "promptlab: 已写入 %s（%d 个数据集，mode=%s）\n", *out, len(datasets), *mode)
	return nil
}

func validateMode(mode string) error {
	switch mode {
	case "all", "round", "daily":
		return nil
	}
	return fmt.Errorf("未知 -mode %q（可选 all、round、daily）", mode)
}

func selectDatasets(key string) ([]promptlab.Dataset, error) {
	all := promptlab.Datasets()
	if key == "" || key == "all" {
		return all, nil
	}
	for _, ds := range all {
		if ds.Key == key {
			return []promptlab.Dataset{ds}, nil
		}
	}
	keys := make([]string, 0, len(all))
	for _, ds := range all {
		keys = append(keys, ds.Key)
	}
	return nil, fmt.Errorf("未知 -dataset %q（可选 all、%s）", key, strings.Join(keys, "、"))
}

func missingModelConfig(baseURL, apiKey, model string) []string {
	var missing []string
	if strings.TrimSpace(baseURL) == "" {
		missing = append(missing, "base-url")
	}
	if strings.TrimSpace(apiKey) == "" {
		missing = append(missing, "api-key")
	}
	if strings.TrimSpace(model) == "" {
		missing = append(missing, "model")
	}
	return missing
}

// buildDocument renders the markdown report for the selected datasets. It is
// pure rendering plus the optional model calls; all prompt text comes from
// internal/promptlab and the production packages.
func buildDocument(ctx context.Context, datasets []promptlab.Dataset, mode string, dryRun bool, client *ai.Client) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "# 提示词评测 %s / %s\n\n", summary.PromptVersion, report.PromptVersion)
	for _, ds := range datasets {
		fmt.Fprintf(&b, "## 数据集 %s：%s\n\n", ds.Key, ds.Title)
		if mode == "all" || mode == "round" {
			if err := writeRoundSection(&b, ctx, ds, dryRun, client); err != nil {
				return "", err
			}
		}
		if mode == "all" || mode == "daily" {
			if err := writeDailySection(&b, ctx, ds, dryRun, client); err != nil {
				return "", err
			}
		}
	}
	return b.String(), nil
}

func writeRoundSection(b *strings.Builder, ctx context.Context, ds promptlab.Dataset, dryRun bool, client *ai.Client) error {
	system := summary.SystemPrompt()
	user := promptlab.RoundUserPrompt(ds)
	candidates := promptlab.RoundPromptInput(ds).Candidates

	raw := "（dry-run：未调用模型）"
	var validation error
	if !dryRun {
		response, err := client.Complete(ctx, system, user, temperature)
		if err != nil {
			return fmt.Errorf("数据集 %s 本轮总结模型调用失败: %w", ds.Key, err)
		}
		raw = response
		_, validation = summary.ParseReply(response, candidates)
	}

	b.WriteString("### 本轮总结\n\n")
	writePromptSection(b, "系统提示词", system)
	writePromptSection(b, "用户提示词", user)
	b.WriteString("#### 模型原始输出\n")
	writeFenced(b, raw)
	b.WriteString("\n#### 校验结果\n")
	writeValidation(b, dryRun, validation)
	return nil
}

func writeDailySection(b *strings.Builder, ctx context.Context, ds promptlab.Dataset, dryRun bool, client *ai.Client) error {
	system := promptlab.DailySystemPrompt()
	toolDescription := promptlab.DailyTipsToolDescription()
	user := promptlab.DailyTipsUserPrompt(ds)
	candidates := promptlab.DailyTipCandidates(ds)

	raw := "（dry-run：未调用模型）"
	var validation error
	if !dryRun {
		response, err := client.Complete(ctx, system, user, temperature)
		if err != nil {
			return fmt.Errorf("数据集 %s 每日总结模型调用失败: %w", ds.Key, err)
		}
		raw = response
		tips, parseErr := parseDailyTips(response)
		if parseErr != nil {
			validation = parseErr
		} else {
			validation = report.ValidateReportTips(tips, candidates)
		}
	}

	b.WriteString("### 每日总结背诵技巧\n\n")
	writePromptSection(b, "系统提示词（生产 AgentInstruction）", system)
	writePromptSection(b, "工具说明", toolDescription)
	writePromptSection(b, "评测用户消息", user)
	b.WriteString("#### 模型原始输出\n")
	writeFenced(b, raw)
	b.WriteString("\n#### 校验结果\n")
	writeValidation(b, dryRun, validation)
	return nil
}

func writeValidation(b *strings.Builder, dryRun bool, validation error) {
	switch {
	case dryRun:
		b.WriteString("（dry-run：未校验）\n\n")
	case validation != nil:
		fmt.Fprintf(b, "失败：%v\n\n", validation)
	default:
		b.WriteString("通过\n\n")
	}
}

func writePromptSection(b *strings.Builder, title, text string) {
	fmt.Fprintf(b, "#### %s\n", title)
	writeFenced(b, text)
	b.WriteString("\n")
}

// writeFenced writes text in a text code fence longer than any backtick run in
// the text, so model output containing a fence cannot break the document.
func writeFenced(b *strings.Builder, text string) {
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	b.WriteString(fence)
	b.WriteString("text\n")
	b.WriteString(text)
	if !strings.HasSuffix(text, "\n") {
		b.WriteString("\n")
	}
	b.WriteString(fence)
	b.WriteString("\n")
}

// parseDailyTips extracts the tips array from the model's JSON reply. Text
// around the object and Markdown fences are tolerated, mirroring how the
// production write_report arguments are decoded.
func parseDailyTips(raw string) ([]report.WriteTip, error) {
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start < 0 || end < start {
		return nil, errors.New("回复里没有 JSON 对象")
	}
	var body struct {
		Tips []report.WriteTip `json:"tips"`
	}
	if err := json.Unmarshal([]byte(raw[start:end+1]), &body); err != nil {
		return nil, errors.New("JSON 解析失败：" + err.Error())
	}
	return body.Tips, nil
}
