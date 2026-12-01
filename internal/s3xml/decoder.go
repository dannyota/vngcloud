package s3xml

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	// ErrInvalid reports invalid XML.
	ErrInvalid = errors.New("storage: invalid object XML response")
	// ErrRead reports an XML read failure.
	ErrRead = errors.New("storage: object XML response read failed")
	// ErrLimit reports an XML size limit.
	ErrLimit = errors.New("storage: object XML response exceeds byte limit")
)

// Decoder reads a bounded, validated S3 XML document.
type Decoder struct {
	anyRoot  bool
	decoder  *xml.Decoder
	syntax   *objectXMLTokenReader
	reader   *objectXMLReader
	roots    []string
	depth    int
	started  bool
	ended    bool
	initial  bool
	terminal error
}

// NewDecoder reads an S3 XML document with one of the allowed roots.
func NewDecoder(r io.Reader, maxBytes int64, roots ...string) *Decoder {
	d := &Decoder{roots: slices.Clone(roots), initial: true}
	if r == nil || maxBytes < 0 {
		d.terminal = ErrInvalid
		return d
	}
	d.reader = &objectXMLReader{source: r, remaining: maxBytes}
	d.syntax = &objectXMLTokenReader{decoder: xml.NewDecoder(d.reader)}
	d.decoder = xml.NewTokenDecoder(d.syntax)
	return d
}

// NewAnyDecoder reads an S3 XML document with any root.
func NewAnyDecoder(r io.Reader, maxBytes int64) *Decoder {
	d := NewDecoder(r, maxBytes)
	d.anyRoot = true
	return d
}

// Token returns the next validated XML token.
func (d *Decoder) Token() (xml.Token, error) {
	if d.terminal != nil {
		return nil, d.terminal
	}
	token, err := d.decoder.Token()
	if d.reader.terminal != nil && !errors.Is(d.reader.terminal, io.EOF) {
		return d.finish(d.reader.terminal)
	}
	if err != nil {
		if errors.Is(err, io.EOF) && d.ended && d.depth == 0 {
			return d.finish(io.EOF)
		}
		return d.finish(ErrInvalid)
	}
	switch token := token.(type) {
	case xml.StartElement:
		if d.ended || d.depth == 16 {
			return d.finish(ErrInvalid)
		}
		seen := make(map[xml.Name]struct{}, len(token.Attr))
		declarations := make(map[xml.Name]struct{})
		for i, attr := range token.Attr {
			name, names := attr.Name, seen
			raw := d.syntax.attributes[i]
			if raw.Space == "xmlns" || (raw.Space == "" && raw.Local == "xmlns") {
				name, names = raw, declarations
			}
			if _, duplicate := names[name]; duplicate {
				return d.finish(ErrInvalid)
			}
			names[name] = struct{}{}
		}
		if d.depth == 0 {
			if d.started || (!d.anyRoot && !slices.Contains(d.roots, token.Name.Local)) ||
				(token.Name.Space != "" && token.Name.Space != "http://s3.amazonaws.com/doc/2006-03-01/") {
				return d.finish(ErrInvalid)
			}
			d.started = true
		}
		d.depth++
	case xml.EndElement:
		d.depth--
		if d.depth == 0 {
			d.ended = true
		}
	case xml.CharData:
		if !utf8.Valid(token) || (d.depth == 0 && !objectXMLWhitespace(token)) {
			return d.finish(ErrInvalid)
		}
	case xml.Comment:
		if !utf8.Valid(token) {
			return d.finish(ErrInvalid)
		}
	case xml.ProcInst:
		if !d.initial || token.Target != "xml" || !objectXMLDeclaration(token.Inst) {
			return d.finish(ErrInvalid)
		}
	case xml.Directive:
		return d.finish(ErrInvalid)
	}
	d.initial = false
	return token, nil
}

func (d *Decoder) finish(err error) (xml.Token, error) {
	d.terminal = err
	d.decoder, d.syntax, d.reader, d.roots = nil, nil, nil, nil
	return nil, err
}

type objectXMLTokenReader struct {
	decoder    *xml.Decoder
	attributes []xml.Name
}

func (r *objectXMLTokenReader) Token() (xml.Token, error) {
	token, err := r.decoder.RawToken()
	if start, ok := token.(xml.StartElement); ok {
		r.attributes = make([]xml.Name, len(start.Attr))
		for i, attr := range start.Attr {
			r.attributes[i] = attr.Name
		}
	}
	return token, err
}

func objectXMLWhitespace(data []byte) bool {
	for _, b := range data {
		if b != ' ' && b != '\t' && b != '\r' && b != '\n' {
			return false
		}
	}
	return true
}

func objectXMLDeclaration(inst []byte) bool {
	version, rest, ok := objectXMLDeclarationField(string(inst), "version")
	if !ok || version != "1.0" {
		return false
	}
	for _, name := range []string{"encoding", "standalone"} {
		field := strings.TrimLeft(rest, " \t\r\n")
		if field == "" {
			return true
		}
		if field == rest {
			return false
		}
		if !strings.HasPrefix(field, name) {
			continue
		}
		var value string
		value, rest, ok = objectXMLDeclarationField(field, name)
		if !ok || (name == "encoding" && !strings.EqualFold(value, "UTF-8")) ||
			(name == "standalone" && value != "yes" && value != "no") {
			return false
		}
	}
	return strings.TrimLeft(rest, " \t\r\n") == ""
}

func objectXMLDeclarationField(text, name string) (value, rest string, ok bool) {
	rest, ok = strings.CutPrefix(text, name)
	if !ok {
		return "", "", false
	}
	rest = strings.TrimLeft(rest, " \t\r\n")
	rest, ok = strings.CutPrefix(rest, "=")
	if !ok {
		return "", "", false
	}
	rest = strings.TrimLeft(rest, " \t\r\n")
	if len(rest) == 0 || (rest[0] != '\'' && rest[0] != '"') {
		return "", "", false
	}
	end := strings.IndexByte(rest[1:], rest[0])
	if end < 0 {
		return "", "", false
	}
	return rest[1 : end+1], rest[end+2:], true
}

type objectXMLReader struct {
	source    io.Reader
	remaining int64
	terminal  error
}

func (r *objectXMLReader) Read(p []byte) (int, error) {
	if r.terminal != nil {
		return 0, r.terminal
	}
	if len(p) == 0 {
		return 0, nil
	}
	probe := r.remaining == 0
	if probe {
		p = p[:1]
	} else {
		p = p[:min(int64(len(p)), r.remaining)]
	}
	n, err := r.source.Read(p)
	if n < 0 || n > len(p) {
		r.terminal = ErrRead
		return 0, r.terminal
	}
	switch {
	case errors.Is(err, context.Canceled):
		r.terminal = errors.Join(ErrRead, context.Canceled)
	case errors.Is(err, context.DeadlineExceeded):
		r.terminal = errors.Join(ErrRead, context.DeadlineExceeded)
	case probe && n != 0:
		r.terminal = ErrLimit
	case err == io.EOF:
		r.terminal = io.EOF
	case err != nil:
		r.terminal = ErrRead
	}
	if probe {
		return 0, r.terminal
	}
	r.remaining -= int64(n)
	return n, r.terminal
}
