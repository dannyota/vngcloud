package transport

import (
	"context"
	"reflect"
	"unicode/utf8"
)

const maxInventoryIDBytes = 1024

type inventoryScanState struct {
	route DecisionRouteID
	pages []*decisionEvidenceState
	ids   map[string]bool
	rows  map[*decisionEvidenceState]map[string]bool
}

// InventoryScan is the identifier set of one complete inventory scan.
type InventoryScan struct{ state *inventoryScanState }

// VerifyInventoryScan binds receipts and row IDs as one complete scan; the caller proves completeness first.
func VerifyInventoryScan(ctx context.Context, pages []DecisionEvidence, ids [][]string) (InventoryScan, error) {
	if err := ctx.Err(); err != nil {
		return InventoryScan{}, err
	}
	if len(pages) == 0 || len(pages) != len(ids) || pages[0].state == nil {
		return InventoryScan{}, errDecisionUnavailable
	}
	first := pages[0].state
	scope := first.scope
	if scope == nil || scope != CredentialScopeOf(ctx) {
		return InventoryScan{}, errDecisionUnavailable
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if scope.decisionRevoked {
		return InventoryScan{}, ErrDecisionRevoked
	}
	if scope.exhausted {
		return InventoryScan{}, ErrCredentialLimit
	}
	if scope.redactionFailed {
		return InventoryScan{}, ErrRedactionLimit
	}
	row, ok := first.routes[first.route]
	if !ok || row.NeedsGuard || row.Create != nil || row.MaxRows <= 0 || row.MaxPages <= 0 || len(pages) > row.MaxPages {
		return InventoryScan{}, errDecisionUnavailable
	}
	scan := &inventoryScanState{route: first.route, ids: make(map[string]bool), rows: make(map[*decisionEvidenceState]map[string]bool, len(pages))}
	urls := make(map[string]bool, len(pages))
	seen := make(map[*decisionEvidenceState]bool, len(pages))
	for i, page := range pages {
		s := page.state
		if s == nil || seen[s] || s.scope != scope || s.route != first.route || s.policy != first.policy || s.identity != first.identity || s.credential != first.credential || !reflect.DeepEqual(s.target, first.target) || s.absence != nil || s.empty || s.probe != nil || s.scan != nil || s.publication == nil || !s.publication.accepted || urls[s.request.URL] || len(ids[i]) > row.MaxRows {
			return InventoryScan{}, errDecisionUnavailable
		}
		seen[s] = true
		urls[s.request.URL] = true
		scan.rows[s] = make(map[string]bool, len(ids[i]))
		for _, id := range ids[i] {
			if id == "" || len(id) > maxInventoryIDBytes || !utf8.ValidString(id) || scan.ids[id] || !screenSource(scope, id) {
				return InventoryScan{}, errDecisionUnavailable
			}
			scan.ids[id] = true
			scan.rows[s][id] = true
		}
		scan.pages = append(scan.pages, s)
	}
	for _, s := range scan.pages {
		s.scan = scan
	}
	return InventoryScan{state: scan}, nil
}
