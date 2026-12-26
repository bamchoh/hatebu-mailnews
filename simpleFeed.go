package main

import (
	"fmt"
	"html"
	"strings"

	"github.com/mmcdole/gofeed"
)

// simpleFeedHTMLBuilder returns an HTML fragment for one section of the news
// mail.
func simpleFeedHTMLBuilder(feed *gofeed.Feed) string {
	var articleHTML strings.Builder


	for _, item := range feed.Items {
		if item.Link == "" {
			continue
		}

		articleHTML.WriteString(
			fmt.Sprintf(
				"<h3>%s</h3>\n",
				html.EscapeString(item.Title),
			),
		)

		articleHTML.WriteString(
			fmt.Sprintf(
				"<p>%s</p>\n",
				html.EscapeString(item.Description),
			),
		)

		articleHTML.WriteString(
			fmt.Sprintf(
				`<p><a href="%s">記事を読む</a></p>`+"\n",
				html.EscapeString(item.Link),
			),
		)
	}


	return articleHTML.String()
}
