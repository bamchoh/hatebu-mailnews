package main

import (
	"fmt"
	"html"
	"strings"

	"github.com/mmcdole/gofeed"
)

func simpleFeedHTMLBuilder(feed *gofeed.Feed) string {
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

	for _, item := range feed.Items {
		if item.Link == "" {
			continue
		}

		articleHTML.WriteString(
			fmt.Sprintf(
				"<h2>%s</h2>\n",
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

	articleHTML.WriteString(`
</body>
</html>
`)

	return articleHTML.String()
}
