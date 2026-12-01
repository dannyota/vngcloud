package transport

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"reflect"
	"strings"

	"danny.vn/vngcloud/internal/s3xml"
)

// AbsenceProof is evidence of a route-specific absence response.
type AbsenceProof struct {
	state *decisionEvidenceState
	kind  AbsenceMatch
}

// Error returns a fixed, non-identifying proof message.
func (*AbsenceProof) Error() string { return "decision absence proof" }

// Kind returns the type of absence evidence.
func (p *AbsenceProof) Kind() AbsenceMatch {
	if p == nil {
		return NoAbsence
	}
	return p.kind
}

// Matches reports whether the proof is usable for the exact request and scope.
func (p *AbsenceProof) Matches(ctx context.Context, request DecisionRequest, kind AbsenceMatch) bool {
	if p == nil || p.state == nil || p.state.scope == nil || p.state.scope != CredentialScopeOf(ctx) || ctx.Err() != nil || (kind != Absent && kind != CorroboratesAbsence) || p.kind != kind {
		return false
	}
	scope := p.state.scope
	scope.mu.Lock()
	defer scope.mu.Unlock()
	saved := p.state.request
	return !scope.decisionRevoked && !scope.exhausted && !scope.redactionFailed && ctx.Err() == nil && saved.Route == request.Route && saved.Method == request.Method && saved.URL == request.URL && saved.Missing == request.Missing && saved.AbsenceRule == request.AbsenceRule && reflect.DeepEqual(saved.Target, request.Target) && reflect.DeepEqual(saved.Selectors, request.Selectors) && reflect.DeepEqual(saved.SourceSlots, request.SourceSlots) && reflect.DeepEqual(saved.Sources, request.Sources) && reflect.DeepEqual(saved.ReplyFields, request.ReplyFields) && reflect.DeepEqual(saved.Schema, request.Schema) && saved.Guard == request.Guard && saved.Pin == request.Pin
}

// Absence returns the proof attached to an absence receipt.
func (e DecisionEvidence) Absence() *AbsenceProof {
	if e.state == nil {
		return nil
	}
	return e.state.absence
}

func unsafeAbsenceBody(body []byte, values map[string]bool) bool {
	if unsafeResponseBounded(body, values, false, 64) {
		return true
	}
	if !bytes.HasPrefix(bytes.TrimSpace(body), []byte("<")) {
		return false
	}
	decoder := s3xml.NewAnyDecoder(bytes.NewReader(body), int64(len(body)))
	depth := 0
	var textStack []*strings.Builder
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return depth != 0
		}
		if err != nil {
			return true
		}
		var texts []string
		switch t := token.(type) {
		case xml.StartElement:
			depth++
			textStack = append(textStack, &strings.Builder{})
			if depth > 64 {
				return true
			}
			texts = append(texts, t.Name.Space, t.Name.Local)
			for _, attr := range t.Attr {
				texts = append(texts, attr.Name.Space, attr.Name.Local, attr.Value)
			}
		case xml.EndElement:
			if len(textStack) == 0 {
				return true
			}
			texts = append(texts, textStack[len(textStack)-1].String())
			textStack = textStack[:len(textStack)-1]
			depth--
		case xml.CharData:
			for i := range textStack {
				_, _ = textStack[i].Write(t)
			}
			if len(textStack) == 0 {
				texts = append(texts, string(t))
			}
		case xml.Directive:
			return true
		case xml.ProcInst:
			texts = append(texts, t.Target, string(t.Inst))
		}
		for _, text := range texts {
			for value := range values {
				if value != "" && strings.Contains(text, value) {
					return true
				}
			}
		}
	}
}
