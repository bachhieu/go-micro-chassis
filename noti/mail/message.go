package mail

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	netmail "net/mail"
	"net/textproto"
	"path/filepath"
	"strings"
	"time"
)

// Message is one email. Addresses are "ann@example.com" or
// "Ann <ann@example.com>".
type Message struct {
	From    string // empty: ClientConfig.From
	To      []string
	CC      []string
	BCC     []string // the other recipients do not see them
	ReplyTo string
	Subject string
	// Text is the plain text body. With an HTML body too, the reader picks one.
	Text string
	// HTML is the HTML body, sent as is: prefer Template for values that come
	// from users.
	HTML string
	// Template makes the HTML body from Data, in place of HTML. It escapes the
	// values. Parse it once, when the service starts.
	Template    *template.Template
	Data        any
	Attachments []Attachment
}

// Attachment is a file sent with a message.
type Attachment struct {
	Name string
	// ContentType is found from the extension of Name when empty.
	ContentType string
	Content     []byte
}

// envelope is a message ready for the SMTP server.
type envelope struct {
	from string
	to   []string // every recipient, BCC included
	data []byte
}

// encode checks m and writes it in the format of RFC 5322.
func (m Message) encode(defaultFrom string, now time.Time) (envelope, error) {
	from, err := netmail.ParseAddress(cmp.Or(m.From, defaultFrom))
	if err != nil {
		return envelope{}, fmt.Errorf("from: %w", err)
	}
	e := envelope{from: from.Address}
	header := textproto.MIMEHeader{}
	header.Set("From", from.String())
	for _, list := range []struct {
		name      string
		addresses []string
	}{{"To", m.To}, {"Cc", m.CC}, {"Bcc", m.BCC}} {
		var shown []string
		for _, s := range list.addresses {
			a, err := netmail.ParseAddress(s)
			if err != nil {
				return envelope{}, fmt.Errorf("%s: %w", strings.ToLower(list.name), err)
			}
			e.to = append(e.to, a.Address)
			shown = append(shown, a.String())
		}
		if len(shown) > 0 && list.name != "Bcc" {
			header.Set(list.name, strings.Join(shown, ",\r\n "))
		}
	}
	if len(e.to) == 0 {
		return envelope{}, errors.New("no recipient")
	}
	if m.ReplyTo != "" {
		a, err := netmail.ParseAddress(m.ReplyTo)
		if err != nil {
			return envelope{}, fmt.Errorf("reply-to: %w", err)
		}
		header.Set("Reply-To", a.String())
	}
	_, domain, _ := strings.Cut(from.Address, "@")
	header.Set("Subject", fold("Subject: ", mime.QEncoding.Encode("utf-8", m.Subject))) // encodes line breaks too
	header.Set("Date", now.Format(time.RFC1123Z))
	header.Set("Message-ID", "<"+rand.Text()+"@"+domain+">")
	header.Set("MIME-Version", "1.0")

	body, err := m.body()
	if err != nil {
		return envelope{}, err
	}
	var b bytes.Buffer
	for _, name := range []string{"From", "To", "Cc", "Reply-To", "Subject", "Date", "Message-ID", "MIME-Version"} {
		if v := header.Get(name); v != "" {
			fmt.Fprintf(&b, "%s: %s\r\n", name, v)
		}
	}
	for _, name := range []string{"Content-Type", "Content-Transfer-Encoding"} {
		if v := body.header.Get(name); v != "" {
			fmt.Fprintf(&b, "%s: %s\r\n", name, v)
		}
	}
	b.WriteString("\r\n")
	b.Write(body.content)
	e.data = b.Bytes()
	return e, nil
}

// fold breaks the value of a header at its spaces: servers refuse lines of more
// than 998 bytes.
func fold(name, value string) string {
	var b strings.Builder
	n := len(name)
	for i, word := range strings.Split(value, " ") {
		if i > 0 {
			if n+1+len(word) > lineLen {
				b.WriteString("\r\n")
				n = 0
			}
			b.WriteString(" ")
			n++
		}
		b.WriteString(word)
		n += len(word)
	}
	return b.String()
}

// part is a MIME part.
type part struct {
	header  textproto.MIMEHeader
	content []byte
}

// body returns the text and the HTML as alternatives, then the attachments.
func (m Message) body() (part, error) {
	html := m.HTML
	if m.Template != nil {
		if html != "" {
			return part{}, errors.New("set HTML or Template, not both")
		}
		var b strings.Builder
		if err := m.Template.Execute(&b, m.Data); err != nil {
			return part{}, fmt.Errorf("template: %w", err)
		}
		html = b.String()
	}

	var texts []part
	if m.Text != "" || html == "" {
		texts = append(texts, textPart("text/plain", m.Text))
	}
	if html != "" {
		texts = append(texts, textPart("text/html", html))
	}
	body, err := join("alternative", texts)
	if err != nil {
		return part{}, err
	}
	parts := []part{body}
	for _, a := range m.Attachments {
		p, err := a.part()
		if err != nil {
			return part{}, err
		}
		parts = append(parts, p)
	}
	return join("mixed", parts)
}

// join returns the only part, or a multipart of all of them.
func join(kind string, parts []part) (part, error) {
	if len(parts) == 1 {
		return parts[0], nil
	}
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for _, p := range parts {
		pw, err := w.CreatePart(p.header)
		if err != nil {
			return part{}, fmt.Errorf("write part: %w", err)
		}
		if _, err := pw.Write(p.content); err != nil {
			return part{}, fmt.Errorf("write part: %w", err)
		}
	}
	if err := w.Close(); err != nil {
		return part{}, fmt.Errorf("write part: %w", err)
	}
	header := textproto.MIMEHeader{}
	header.Set("Content-Type", mime.FormatMediaType("multipart/"+kind, map[string]string{"boundary": w.Boundary()}))
	return part{header: header, content: b.Bytes()}, nil
}

func textPart(contentType, s string) part {
	var b bytes.Buffer
	w := quotedprintable.NewWriter(&b)
	_, _ = io.WriteString(w, s) // a buffer never fails
	_ = w.Close()
	header := textproto.MIMEHeader{}
	header.Set("Content-Type", contentType+"; charset=utf-8")
	header.Set("Content-Transfer-Encoding", "quoted-printable")
	return part{header: header, content: b.Bytes()}
}

// lineLen is the longest line of base64 that RFC 2045 allows, and of a header
// that RFC 2047 does.
const lineLen = 76

func (a Attachment) part() (part, error) {
	if a.Name == "" {
		return part{}, errors.New("attachment without a name")
	}
	contentType := cmp.Or(a.ContentType, mime.TypeByExtension(filepath.Ext(a.Name)), "application/octet-stream")
	if _, _, err := mime.ParseMediaType(contentType); err != nil {
		return part{}, fmt.Errorf("attachment %q: content type: %w", a.Name, err)
	}
	header := textproto.MIMEHeader{}
	header.Set("Content-Type", contentType)
	header.Set("Content-Transfer-Encoding", "base64")
	header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.Name}))

	var b bytes.Buffer
	encoded := base64.StdEncoding.EncodeToString(a.Content)
	for len(encoded) > lineLen {
		b.WriteString(encoded[:lineLen] + "\r\n")
		encoded = encoded[lineLen:]
	}
	b.WriteString(encoded)
	return part{header: header, content: b.Bytes()}, nil
}
