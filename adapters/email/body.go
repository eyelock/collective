package email

import (
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"strings"

	"golang.org/x/text/encoding/htmlindex"
)

// maxMIMEDepth bounds how deeply nested multipart bodies are read.
const maxMIMEDepth = 8

var errUnreadableBody = errors.New("unreadable message body")

// plainText returns the plain text of a message body or body part, given its
// Content-Type, Content-Transfer-Encoding and Content-Disposition values: the
// decoded text/plain parts that are not attachments. HTML and every other type
// are left out, so a message with no plain text part yields "".
func plainText(contentType, encoding, disposition string, body io.Reader, depth int) (string, error) {
	if d, _, err := mime.ParseMediaType(disposition); err == nil && d == "attachment" {
		return "", nil
	}
	mediaType, params := "text/plain", map[string]string{}
	if strings.TrimSpace(contentType) != "" {
		var err error
		if mediaType, params, err = mime.ParseMediaType(contentType); err != nil {
			return "", errUnreadableBody
		}
	}
	switch {
	case strings.HasPrefix(mediaType, "multipart/"):
		return multipartText(params["boundary"], body, depth+1)
	case mediaType == "text/plain":
		return decodeText(encoding, params["charset"], body)
	default:
		return "", nil
	}
}

// multipartText joins the plain text of a multipart body's parts.
func multipartText(boundary string, body io.Reader, depth int) (string, error) {
	if boundary == "" || depth > maxMIMEDepth {
		return "", errUnreadableBody
	}
	parts := multipart.NewReader(body, boundary)
	var texts []string
	for {
		// NextRawPart leaves the transfer encoding to decodeText.
		p, err := parts.NextRawPart()
		if errors.Is(err, io.EOF) {
			return strings.Join(texts, "\n"), nil
		}
		if err != nil {
			return "", errUnreadableBody
		}
		text, err := plainText(p.Header.Get("Content-Type"), p.Header.Get("Content-Transfer-Encoding"),
			p.Header.Get("Content-Disposition"), p, depth)
		if err != nil {
			return "", err
		}
		if text != "" {
			texts = append(texts, text)
		}
	}
}

// decodeText undoes a text part's transfer encoding and converts it to UTF-8.
func decodeText(encoding, charset string, body io.Reader) (string, error) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "7bit", "8bit", "binary":
	case "quoted-printable":
		body = quotedprintable.NewReader(body)
	case "base64":
		body = base64.NewDecoder(base64.StdEncoding, body)
	default:
		return "", errUnreadableBody
	}
	switch strings.ToLower(charset) {
	case "", "utf-8", "us-ascii":
	default:
		enc, err := htmlindex.Get(charset)
		if err != nil {
			return "", errUnreadableBody
		}
		body = enc.NewDecoder().Reader(body)
	}
	b, err := io.ReadAll(body)
	if err != nil {
		return "", errUnreadableBody
	}
	return strings.ToValidUTF8(string(b), "\uFFFD"), nil
}

// replyText returns what the sender wrote in a message body: its plain text
// without quoted history. It is "" when the body cannot be read.
func replyText(headers map[string]string, body string) string {
	text, err := plainText(headers["Content-Type"], headers["Content-Transfer-Encoding"],
		headers["Content-Disposition"], strings.NewReader(body), 0)
	if err != nil {
		return ""
	}
	return StripQuoted(text)
}
