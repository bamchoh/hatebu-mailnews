package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/andygrunwald/go-trending"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/joho/godotenv"
	"github.com/mmcdole/gofeed"
	"golang.org/x/sync/errgroup"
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
		articleHTML.WriteString(
			fmt.Sprintf(
				"<h2><a href=\"%s\">%s</a></h2>\n",
				project.URL,
				project.Name,
			),
		)
		articleHTML.WriteString(
			fmt.Sprintf(
				"<p>%s</p>\n",
				project.Description,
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
					project.Language,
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

	goProjects, err := githubTrending(trending.TimeToday, "go")
	if goProjects != nil {
		sources = append(sources, digestSourceFromTrending("GitHub Trending (Go)", goProjects))
	}
	if err != nil {
		return err
	}

	allProjects, err := githubTrending(trending.TimeToday, "")
	if allProjects != nil {
		sources = append(sources, digestSourceFromTrending("GitHub Trending (全言語)", allProjects))
	}
	if err != nil {
		return err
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
			HTMLBuilder: nhknewsHTMLBuilder,
		},
		{
			URL:         "https://news.web.nhk/n-data/conf/na/rss/cat2.xml",
			Subject:     "NHK News【カテゴリ: 暮らし】",
			HTMLBuilder: nhknewsHTMLBuilder,
		},
		{
			URL:         "https://rss.itmedia.co.jp/rss/2.0/monoist.xml",
			Subject:     "MONOist【カテゴリ: 総合】",
			HTMLBuilder: nhknewsHTMLBuilder,
		},
		{
			URL:         "https://rss.itmedia.co.jp/rss/2.0/mn_fa.xml",
			Subject:     "MONOist【カテゴリ: FA 関連】",
			HTMLBuilder: nhknewsHTMLBuilder,
		},
	}

	var g errgroup.Group
	feeds := make([]*gofeed.Feed, len(rssList))

	for i, rss := range rssList {
		g.Go(func() error {
			feed, err := sendFeedMail(rss.URL, rss.Subject, rss.HTMLBuilder)
			feeds[i] = feed
			return err
		})
	}

	feedErr := g.Wait()

	for i, feed := range feeds {
		if feed != nil {
			sources = append(sources, digestSourceFromFeed(rssList[i].Subject, feed))
		}
	}

	// Send the digest even if some feeds failed, using whatever was fetched.
	return errors.Join(feedErr, sendDigestMail(ctx, sources))
}

func main() {
	if os.Getenv("AWS_LAMBDA_FUNCTION_NAME") != "" {
		lambda.Start(run)
		return
	} else {
		if err := run(context.Background()); err != nil {
			log.Fatal(err)
		}
	}
}
