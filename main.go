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

func githubTrendingHTMLBuilder(projects []trending.Project) string {
	var articleHTML strings.Builder

	articleHTML.WriteString(`
<!DOCTYPE html>
<html>
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
</head>
<body>
`)

	for _, project := range projects {
		projectURL := ""
		if project.URL != nil {
			projectURL = project.URL.String()
		}
		articleHTML.WriteString(
			fmt.Sprintf(
				"<h2><a href=\"%s\">%s</a></h2>\n",
				html.EscapeString(projectURL),
				html.EscapeString(project.Name),
			),
		)
		articleHTML.WriteString(
			fmt.Sprintf(
				"<p>%s</p>\n",
				html.EscapeString(project.Description),
			),
		)
		articleHTML.WriteString(
			fmt.Sprintf(
				"<p>★ %d</p>\n",
				project.Stars,
			),
		)
		if len(project.Language) > 0 {
			articleHTML.WriteString(
				fmt.Sprintf(
					"<p>言語: %s</p>\n",
					html.EscapeString(project.Language),
				),
			)
		}
	}

	articleHTML.WriteString(`
</body>
</html>
`)

	return articleHTML.String()
}

// sendFeedMail fetches the feed and mails it. The parsed feed is returned
// even if sending fails, so the digest can still use it.
func sendFeedMail(rssURL string, subject string, contentBuilder func(*gofeed.Feed) string) (*gofeed.Feed, error) {
	parser := gofeed.NewParser()

	feed, err := parser.ParseURL(rssURL)
	if err != nil {
		return nil, err
	}

	subject = fmt.Sprintf(
		"%s (%s)",
		subject,
		time.Now().Format("2006/01/02"),
	)

	return feed, sendMail(
		os.Getenv("GMAIL_ADDRESS"),
		subject,
		contentBuilder(feed),
	)
}

// githubTrending fetches trending projects and mails them. The projects are
// returned even if sending fails, so the digest can still use them.
func githubTrending(dateRange, language string) ([]trending.Project, error) {
	trend := trending.NewTrending()

	// Show projects of today
	projects, err := trend.GetProjects(dateRange, language)
	if err != nil {
		return nil, err
	}

	githubTrendingHTML := githubTrendingHTMLBuilder(projects)

	var subject string
	if language != "" {
		subject = fmt.Sprintf(
			"GitHub Trending (%s) (%s) (%s)",
			dateRange,
			language,
			time.Now().Format("2006/01/02"),
		)
	} else {
		subject = fmt.Sprintf(
			"GitHub Trending (%s) (Any) (%s)",
			dateRange,
			time.Now().Format("2006/01/02"),
		)
	}

	return projects, sendMail(
		os.Getenv("GMAIL_ADDRESS"),
		subject,
		githubTrendingHTML,
	)
}

type RSSConfig struct {
	URL         string
	Subject     string
	HTMLBuilder func(*gofeed.Feed) string
}

func run(ctx context.Context) error {
	if err := godotenv.Load(); err != nil {
		fmt.Println(".env not found, using environment variables")
	}

	var sources []digestSource
	// failures collects every source that could not be fetched or mailed.
	// One failure does not stop the others.
	var failures []error

	trendingList := []struct {
		Name     string
		Language string
	}{
		{Name: "GitHub Trending (Go)", Language: "go"},
		{Name: "GitHub Trending (全言語)", Language: ""},
	}

	for _, t := range trendingList {
		projects, err := githubTrending(trending.TimeToday, t.Language)
		if projects != nil {
			sources = append(sources, digestSourceFromTrending(t.Name, projects))
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", t.Name, err))
		}
	}

	rssList := []RSSConfig{
		{
			URL:         "https://b.hatena.ne.jp/hotentry/it.rss",
			Subject:     "はてブ【カテゴリ: IT】",
			HTMLBuilder: hatenaHotentryHTMLBuilder,
		},
		{
			URL:         "https://b.hatena.ne.jp/hotentry/all.rss",
			Subject:     "はてブ【カテゴリ: 総合】",
			HTMLBuilder: hatenaHotentryHTMLBuilder,
		},
		{
			URL:         "https://news.web.nhk/n-data/conf/na/rss/cat0.xml",
			Subject:     "NHK News【カテゴリ: 総合】",
			HTMLBuilder: simpleFeedHTMLBuilder,
		},
		{
			URL:         "https://news.web.nhk/n-data/conf/na/rss/cat2.xml",
			Subject:     "NHK News【カテゴリ: 暮らし】",
			HTMLBuilder: simpleFeedHTMLBuilder,
		},
		{
			URL:         "https://rss.itmedia.co.jp/rss/2.0/monoist.xml",
			Subject:     "MONOist【カテゴリ: 総合】",
			HTMLBuilder: simpleFeedHTMLBuilder,
		},
		{
			URL:         "https://rss.itmedia.co.jp/rss/2.0/mn_fa.xml",
			Subject:     "MONOist【カテゴリ: FA 関連】",
			HTMLBuilder: simpleFeedHTMLBuilder,
		},
	}

	var wg sync.WaitGroup
	feeds := make([]*gofeed.Feed, len(rssList))
	feedErrs := make([]error, len(rssList))

	for i, rss := range rssList {
		wg.Go(func() {
			feeds[i], feedErrs[i] = sendFeedMail(rss.URL, rss.Subject, rss.HTMLBuilder)
		})
	}

	wg.Wait()

	for i, rss := range rssList {
		if feeds[i] != nil {
			sources = append(sources, digestSourceFromFeed(rss.Subject, feeds[i]))
		}
		if feedErrs[i] != nil {
			failures = append(failures, fmt.Errorf("%s: %w", rss.Subject, feedErrs[i]))
		}
	}

	// The Claude digest is off unless ENABLE_CLAUDE_DIGEST=true.
	if os.Getenv("ENABLE_CLAUDE_DIGEST") != "true" {
		// Without the digest, mail the failures on their own so they are
		// not silent (the Lambda handler does not report errors).
		var failureMailErr error
		if len(failures) > 0 {
			failureMailErr = sendMail(
				os.Getenv("GMAIL_ADDRESS"),
				fmt.Sprintf("取得・送信エラー (%s)", time.Now().Format("2006/01/02")),
				wrapHTML(failuresHTML(failures)),
			)
		}
		return errors.Join(append(failures, failureMailErr)...)
	}

	// Send the digest even if some sources failed, using whatever was fetched.
	// The digest mail lists the failures, so they are not silent.
	digestErr := sendDigestMail(ctx, sources, failures)

	return errors.Join(append(failures, digestErr)...)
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
