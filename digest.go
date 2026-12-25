package main

import (
	"context"
	"fmt"
	"html"
	"os"
	"strings"
	"time"

	"github.com/andygrunwald/go-trending"
	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/mmcdole/gofeed"
)

const digestModel = "claude-sonnet-5-6"

const digestSystemPrompt = `あなたは毎朝のニュースダイジェストを作る編集者です。
渡される記事一覧（はてなブックマーク、NHK ニュース、MONOist、GitHub Trending）を読み、忙しい読者が 3 分で今日の動きをつかめるダイジェストを日本語で書いてください。

方針:
- 冒頭に「今日の注目」として、ソースをまたいで特に重要・話題の記事を 3〜5 件挙げ、それぞれ 1〜2 文で何が起きたか・なぜ注目かを書く。
- 続けてソースごとに、主な話題を数行の箇条書きでまとめる。似た記事はまとめてよい。全記事を列挙する必要はない。
- 記事に触れるときは、渡された URL でリンクを張る。URL を作ったり変えたりしない。
- 渡された情報にないことは書かない。推測で補わない。

出力形式:
- メール本文に埋め込む HTML の断片だけを出力する（<html> や <body>、コードブロックの囲みは付けない）。
- 使ってよいタグは h2, h3, p, ul, li, a, strong のみ。`

// digestSource is one section of input for the digest (a feed or a trending list).
type digestSource struct {
	Name  string
	Items []digestItem
}

type digestItem struct {
	Title       string
	Description string
	Link        string
	Note        string // source-specific extra info, e.g. bookmark count or stars
}

func digestSourceFromFeed(name string, feed *gofeed.Feed) digestSource {
	src := digestSource{Name: name}
	for _, item := range feed.Items {
		if item.Link == "" {
			continue
		}
		di := digestItem{
			Title:       item.Title,
			Description: item.Description,
			Link:        item.Link,
		}
		if counts := item.Extensions["hatena"]["bookmarkcount"]; len(counts) > 0 {
			di.Note = "ブックマーク数: " + counts[0].Value
		}
		src.Items = append(src.Items, di)
	}
	return src
}

func digestSourceFromTrending(name string, projects []trending.Project) digestSource {
	src := digestSource{Name: name}
	for _, p := range projects {
		note := fmt.Sprintf("★%d", p.Stars)
		if p.Language != "" {
			note += " / 言語: " + p.Language
		}
		link := ""
		if p.URL != nil {
			link = p.URL.String()
		}
		src.Items = append(src.Items, digestItem{
			Title:       p.Name,
			Description: p.Description,
			Link:        link,
			Note:        note,
		})
	}
	return src
}

func buildDigestInput(sources []digestSource) string {
	var b strings.Builder
	fmt.Fprintf(&b, "日付: %s\n\n", time.Now().Format("2006/01/02"))
	for _, src := range sources {
		fmt.Fprintf(&b, "<source name=%q>\n", src.Name)
		for _, item := range src.Items {
			b.WriteString("<item>\n")
			fmt.Fprintf(&b, "タイトル: %s\n", item.Title)
			fmt.Fprintf(&b, "URL: %s\n", item.Link)
			if item.Note != "" {
				fmt.Fprintf(&b, "補足: %s\n", item.Note)
			}
			if item.Description != "" {
				fmt.Fprintf(&b, "概要: %s\n", item.Description)
			}
			b.WriteString("</item>\n")
		}
		b.WriteString("</source>\n\n")
	}
	return b.String()
}

// summarizeDigest asks Claude for an HTML fragment that summarizes all sources.
func summarizeDigest(ctx context.Context, sources []digestSource) (string, error) {
	// Reads ANTHROPIC_API_KEY from the environment.
	client := anthropic.NewClient()

	resp, err := client.Beta.Messages.New(ctx, anthropic.BetaMessageNewParams{
		Model:     digestModel,
		MaxTokens: 16000,
		System: []anthropic.BetaTextBlockParam{
			{Text: digestSystemPrompt},
		},
		Messages: []anthropic.BetaMessageParam{
			anthropic.NewBetaUserMessage(
				anthropic.NewBetaTextBlock(buildDigestInput(sources)),
			),
		},
		OutputConfig: anthropic.BetaOutputConfigParam{
			Effort: anthropic.BetaOutputConfigEffortMedium,
		},
		// If a safety classifier declines, let the API retry on a fallback model.
		Fallbacks: anthropic.BetaFallbacksParamOfDefault(),
		Betas:     []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01},
	})
	if err != nil {
		return "", fmt.Errorf("claude request failed: %w", err)
	}

	switch resp.StopReason {
	case anthropic.BetaStopReasonRefusal:
		return "", fmt.Errorf("claude refused the request (category: %s)", resp.StopDetails.Category)
	case anthropic.BetaStopReasonMaxTokens:
		return "", fmt.Errorf("claude response hit max_tokens before finishing")
	}

	var out strings.Builder
	for _, block := range resp.Content {
		if text, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			out.WriteString(text.Text)
		}
	}
	if out.Len() == 0 {
		return "", fmt.Errorf("claude returned no text (stop_reason: %s)", resp.StopReason)
	}
	return out.String(), nil
}

func wrapHTML(body string) string {
	return `<!DOCTYPE html>
<html>
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
</head>
<body>
` + body + `
</body>
</html>
`
}

// failuresHTML lists sources that could not be fetched or mailed.
func failuresHTML(failures []error) string {
	if len(failures) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<hr>\n<h3>取得・送信できなかったソース</h3>\n<ul>\n")
	for _, f := range failures {
		fmt.Fprintf(&b, "<li>%s</li>\n", html.EscapeString(f.Error()))
	}
	b.WriteString("</ul>\n")
	return b.String()
}

// sendDigestMail summarizes the sources with Claude and mails the result,
// followed by the list of failed sources. If summarizing fails, it mails the
// error instead so a failure is not silent.
func sendDigestMail(ctx context.Context, sources []digestSource, failures []error) error {
	date := time.Now().Format("2006/01/02")
	to := os.Getenv("GMAIL_ADDRESS")

	summary, err := summarizeDigest(ctx, sources)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ダイジェスト作成エラー: %v\n", err)
		return sendMail(
			to,
			fmt.Sprintf("今日のダイジェスト (作成失敗) (%s)", date),
			wrapHTML("<p>ダイジェストの作成に失敗しました。</p><p>"+html.EscapeString(err.Error())+"</p>"+failuresHTML(failures)),
		)
	}

	return sendMail(
		to,
		fmt.Sprintf("今日のダイジェスト (%s)", date),
		wrapHTML(summary+failuresHTML(failures)),
	)
}
