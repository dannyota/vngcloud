package transport

import (
	"context"
	"net/http"

	"danny.vn/vngcloud/internal/routes"
)

// ProjectScope identifies a project in its product and region.
type ProjectScope struct {
	Product    routes.Product
	Region, ID string
}

// DecisionTarget identifies the logical resource addressed by a decision.
type DecisionTarget struct {
	Product                    routes.Product
	Action, ResourceID, Region string
	ParentIDs                  []string
	Project                    ProjectScope
}

// DecisionRouteID identifies a registered decision route.
type DecisionRouteID string

// IdentityPolicy selects the identity continuity contract.
type IdentityPolicy uint8

const (
	// VerifyPrincipal requires verified principal continuity.
	VerifyPrincipal IdentityPolicy = iota
	// SameCredential requires the same credential throughout the operation.
	SameCredential
	// ExactAPIKey requires the exact API key.
	ExactAPIKey
	// PublicDecision describes a public decision route.
	PublicDecision
	// SignedS3 describes a signed S3 decision route.
	SignedS3
)

// SlotKind identifies a location in a request.
type SlotKind uint8

const (
	// PathSegment identifies an escaped path segment.
	PathSegment SlotKind = iota + 1
	// QueryValue identifies a query value.
	QueryValue
	// HeaderValue identifies a header value.
	HeaderValue
	// JSONValue identifies a JSON value.
	JSONValue
	// JSONKey identifies a JSON member name.
	JSONKey
)

// RequestSlot identifies a named request location.
type RequestSlot struct {
	Kind SlotKind
	Name string
}

// SlotValue declares an expected request value or absence.
type SlotValue struct {
	Slot   RequestSlot
	Value  string
	Absent bool
}

// ReplyField identifies a selected response field.
type ReplyField struct {
	Pointer          string
	Key, ArrayLength bool
}

// ReceiptID identifies one decision evidence receipt.
type ReceiptID struct{ state *decisionEvidenceState }

// DecisionRead identifies the read associated with a source.
type DecisionRead struct {
	Route     DecisionRouteID
	Target    DecisionTarget
	URL       string
	Selectors []SlotValue
}

// SourceInput identifies the receipt and field for a source.
type SourceInput struct {
	// Read identifies the expected source request.
	Read DecisionRead
	// Receipt identifies the specific source response.
	Receipt ReceiptID
	// Field identifies the value selected from that response.
	Field ReplyField
}

// SourceSlot declares the expected source inputs for a request slot.
type SourceSlot struct {
	Slot   RequestSlot
	Inputs []SourceInput
}

// Source represents a selected response value.
type Source struct{ state *sourceState }

// SourceBinding represents a bound derived request value.
type SourceBinding struct{ state *sourceBindingState }

// DecisionEvidence represents a verified decision response.
type DecisionEvidence struct{ state *decisionEvidenceState }

// TargetLock represents an authorized immutable mutation target.
type TargetLock struct{ state *targetLockState }

// ProbeKind identifies an identity probe.
type ProbeKind uint8

const (
	// CallerProbe identifies the caller identity read.
	CallerProbe ProbeKind = iota + 1
	// ProjectProbe identifies the project membership read.
	ProjectProbe
)

// AbsenceRule describes route-specific absence evidence.
type AbsenceRule struct {
	Name  string
	Match func(int, string, []byte, DecisionTarget) AbsenceMatch
}

// AbsenceMatch describes the result of an absence classifier.
type AbsenceMatch uint8

const (
	// NoAbsence indicates no absence evidence.
	NoAbsence AbsenceMatch = iota
	// AbsenceCandidate identifies an unproven absence response.
	AbsenceCandidate
	// Absent identifies proven absence.
	Absent
	// CorroboratesAbsence identifies corroborating evidence.
	CorroboratesAbsence
)

// CreateRule declares the routes used to bind a server-assigned identifier.
type CreateRule struct {
	Baseline, IDRoutes              []DecisionRouteID
	RequireAbsence, IDFromInventory bool
}

// DecisionRoute defines the identity and dispatch rules for a decision route.
type DecisionRoute struct {
	Match                                        func(DecisionTarget, *http.Request) bool
	Policy                                       IdentityPolicy
	ProjectNamespace                             routes.Product
	Probes                                       []ProbeKind
	EmptySuccess, OpaqueSuccess                  []int
	MaxPages, MaxRows                            int
	NeedsGuard, Once, Idempotent, SideEffectFree bool
	Absence                                      *AbsenceRule
	Refusal                                      *RefusalRule
	Create                                       *CreateRule
}

// IdentityVerifier verifies a selected credential's principal and project.
type IdentityVerifier func(context.Context, *IdentityProbe, Principal, ProjectScope) (VerifiedIdentity, DecisionEvidence, error)

// IdentityProbe supplies authenticated identity probes.
type IdentityProbe struct {
	client      *Client
	route       DecisionRouteID
	target      DecisionTarget
	bearer      string
	beforeProbe func(context.Context) error
}

// Principal identifies an authenticated account principal.
type Principal struct {
	Authority, UserType, UserID string
	AccountID                   int64
}

// VerifiedIdentity contains the verified principal and project membership.
type VerifiedIdentity struct {
	Principal                 Principal
	Project                   ProjectScope
	ProjectUserID, ProjectRow int
}
