package main

import (
	"encoding/base64"
	"fmt"
	"mime"
	"net/smtp"
	"os"
	"strings"
)

func sendMail(to, subject, body string) error {
	from := os.Getenv("GMAIL_ADDRESS")
	password := os.Getenv("GMAIL_APP_PASSWORD")

	if from == "" || password == "" {
		return fmt.Errorf("GMAIL_ADDRESS or GMAIL_APP_PASSWORD is not set")
	}

	smtpHost := "smtp.gmail.com"
	smtpPort := "587"

	auth := smtp.PlainAuth(
		"",
		from,
		password,
		smtpHost,
	)

	// SMTP allows at most 998 bytes per line, and long Japanese lines in the
	// HTML exceed that. Base64 in 76-character lines keeps every line short
	// and is smaller than quoted-printable for mostly Japanese text.
	encoded := base64.StdEncoding.EncodeToString([]byte(body))
	var encodedBody strings.Builder
	for len(encoded) > 76 {
		encodedBody.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	encodedBody.WriteString(encoded + "\r\n")

	header := "From: " + from + "\r\n" +
		"To: " + to + "\r\n" +
		// Non-ASCII text in a header must be MIME encoded (RFC 2047).
		"Subject: " + mime.BEncoding.Encode("UTF-8", subject) + "\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/html; charset=UTF-8\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"\r\n"

	message := []byte(header + encodedBody.String())

	return smtp.SendMail(
		smtpHost+":"+smtpPort,
		auth,
		from,
		[]string{to},
		message,
	)
}
