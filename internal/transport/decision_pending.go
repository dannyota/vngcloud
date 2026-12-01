package transport

import "errors"

var errDecisionUnavailable = errors.New("decision evidence is unavailable")

// SourceTransform combines selected source values.
type SourceTransform func(values []string) (string, error)
