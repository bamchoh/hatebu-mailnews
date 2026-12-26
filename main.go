package main

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/andygrunwald/go-trending"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/joho/godotenv"
	"github.com/mmcdole/gofeed"
)

// githubTrendingHTMLBuilder returns an HTML fragment for one section of the
// news mail.
func githubTrendingHTMLBuilder(projects []trending.Project) string {
	var articleHTML strings.Builder

	for _, project := range projects {
		projectURL := ""
		if project.URL != nil {
			projectURL = project.URL.String()
		}
		fmt.Fprintf(&articleHTML,
			"<h3><a href=\"%s\">%s</a></h3>\n",
			html.EscapeString(projectURL),
			html.EscapeString(project.Name),
		)
		fmt.Fprintf(&articleHTML, "<p>%s</p>\n", html.EscapeString(project.Description))
		fmt.Fprintf(&articleHTML, "<p>★ %d</p>\n", project.Stars)
		if len(project.Language) > 0 {
			fmt.Fprintf(&articleHTML, "<p>言語: %s</p>\n", html.EscapeString(project.Language))
		}
	}

	return articleHTML.String()
}

// newsSection is one source in the news mail.
type newsSection struct {
	Title string
	Count int
	Body  string // HTML fragment; empty if fetching failed
	Err   error
}

// newsSource is one source of the news mail. fetch returns the section, and
// the fetched items for the Claude digest (nil if fetching failed).
type newsSource struct {
	Title string
	fetch func(title string) (newsSection, *digestSource)
}

func feedSource(url string, htmlBuilder func(*gofeed.Feed) string) func(string) (newsSection, *digestSource) {
	return func(title string) (newsSection, *digestSource) {
		feed, err := gofeed.NewParser().ParseURL(url)
		if err != nil {
			return newsSection{Title: title, Err: err}, nil
		}

		count := 0
		for _, item := range feed.Items {
			if item.Link != "" {
				count++
			}
		}

		digest := digestSourceFromFeed(title, feed)
		return newsSection{Title: title, Count: count, Body: htmlBuilder(feed)}, &digest
	}
}

func trendingSource(language string) func(string) (newsSection, *digestSource) {
	return func(title string) (newsSection, *digestSource) {
		projects, err := trending.NewTrending().GetProjects(trending.TimeToday, language)
		if err != nil {
			return newsSection{Title: title, Err: err}, nil
		}

		digest := digestSourceFromTrending(title, projects)
		return newsSection{Title: title, Count: len(projects), Body: githubTrendingHTMLBuilder(projects)}, &digest
	}
}

// newsMailHTML puts every section into one mail, with a table of contents
// at the top. A section that could not be fetched shows its error.
func newsMailHTML(sections []newsSection) string {
	var b strings.Builder

	b.WriteString("<h2>目次</h2>\n<ul>\n")
	for i, sec := range sections {
		status := fmt.Sprintf("%d件", sec.Count)
		if sec.Err != nil {
			status = "取得失敗"
		}
		fmt.Fprintf(&b, "<li><a href=\"#section-%d\">%s</a> (%s)</li>\n", i, html.EscapeString(sec.Title), status)
	}
	b.WriteString("</ul>\n")

	for i, sec := range sections {
		fmt.Fprintf(&b, "<hr>\n<h2 id=\"section-%d\"><a name=\"section-%d\"></a>%s</h2>\n", i, i, html.EscapeString(sec.Title))
		if sec.Err != nil {
			fmt.Fprintf(&b, "<p>取得できませんでした: %s</p>\n", html.EscapeString(sec.Err.Error()))
			continue
		}
		b.WriteString(sec.Body)
	}

	return wrapHTML(b.String())
}

func run(ctx context.Context) error {
	if err := godotenv.Load(); err != nil {
		fmt.Println(".env not found, using environment variables")
	}

	// Sections appear in this order. Gmail clips a mail over about 102KB and
	// hides the rest behind "View entire message", so the large Hatena
	// sections go last and the short ones stay visible.
	sourceList := []newsSource{
		{Title: "NHK News【カテゴリ: 総合】", fetch: feedSource("https://news.web.nhk/n-data/conf/na/rss/cat0.xml", simpleFeedHTMLBuilder)},
		{Title: "NHK News【カテゴリ: 暮らし】", fetch: feedSource("https://news.web.nhk/n-data/conf/na/rss/cat2.xml", simpleFeedHTMLBuilder)},
		{Title: "MONOist【カテゴリ: 総合】", fetch: feedSource("https://rss.itmedia.co.jp/rss/2.0/monoist.xml", simpleFeedHTMLBuilder)},
		{Title: "MONOist【カテゴリ: FA 関連】", fetch: feedSource("https://rss.itmedia.co.jp/rss/2.0/mn_fa.xml", simpleFeedHTMLBuilder)},
		{Title: "GitHub Trending (Go)", fetch: trendingSource("go")},
		{Title: "GitHub Trending (全言語)", fetch: trendingSource("")},
		{Title: "はてブ【カテゴリ: IT】", fetch: feedSource("https://b.hatena.ne.jp/hotentry/it.rss", hatenaHotentryHTMLBuilder)},
		{Title: "はてブ【カテゴリ: 総合】", fetch: feedSource("https://b.hatena.ne.jp/hotentry/all.rss", hatenaHotentryHTMLBuilder)},
	}

	// Fetch every source at once.
	sections := make([]newsSection, len(sourceList))
	digests := make([]*digestSource, len(sourceList))

	var wg sync.WaitGroup
	for i, src := range sourceList {
		wg.Go(func() {
			sections[i], digests[i] = src.fetch(src.Title)
		})
	}
	wg.Wait()

	// failures collects every source that could not be fetched.
	// One failure does not stop the others.
	var failures []error
	for _, sec := range sections {
		if sec.Err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", sec.Title, sec.Err))
		}
	}

	newsErr := sendMail(
		os.Getenv("GMAIL_ADDRESS"),
		fmt.Sprintf("今日のニュース (%s)", time.Now().Format("2006/01/02")),
		newsMailHTML(sections),
	)
	if newsErr != nil {
		newsErr = fmt.Errorf("news mail: %w", newsErr)
	}

	// The Claude digest is off unless ENABLE_CLAUDE_DIGEST=true.
	if os.Getenv("ENABLE_CLAUDE_DIGEST") != "true" {
		return errors.Join(append(failures, newsErr)...)
	}

	var sources []digestSource
	for _, d := range digests {
		if d != nil {
			sources = append(sources, *d)
		}
	}

	// Send the digest even if some sources failed, using whatever was fetched.
	// The digest mail lists the failures, so they are not silent.
	digestErr := sendDigestMail(ctx, sources, failures)

	return errors.Join(append(failures, newsErr, digestErr)...)
}

// lambdaHandler logs errors instead of returning them. A returned error makes
// Lambda retry an asynchronous invocation, which would send every mail that
// already went out a second time.
func lambdaHandler(ctx context.Context) error {
	if err := run(ctx); err != nil {
		log.Printf("run finished with errors: %v", err)
	}
	return nil
}

func main() {
	if os.Getenv("AWS_LAMBDA_FUNCTION_NAME") != "" {
		lambda.Start(lambdaHandler)
		return
	}

	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}
