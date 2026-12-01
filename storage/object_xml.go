package storage

import (
	"io"

	"danny.vn/vngcloud/internal/s3xml"
)

var (
	errObjectXMLInvalid = s3xml.ErrInvalid
	errObjectXMLRead    = s3xml.ErrRead
)

type objectXMLDecoder = s3xml.Decoder

func newObjectXMLDecoder(r io.Reader, maxBytes int64, roots ...string) *objectXMLDecoder {
	return s3xml.NewDecoder(r, maxBytes, roots...)
}

func objectXMLWhitespace(data []byte) bool {
	for _, b := range data {
		if b != ' ' && b != '\t' && b != '\r' && b != '\n' {
			return false
		}
	}
	return true
}
