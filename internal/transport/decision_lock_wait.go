package transport

import (
	"reflect"
	"slices"
)

func preflightReceipt(s *decisionEvidenceState, write DecisionRoute) bool {
	if s.lock != nil || s.probe != nil || s.empty {
		return false
	}
	if row, ok := s.routes[s.route]; ok && row.NeedsGuard {
		return false
	}
	if s.absence == nil {
		return true
	}
	return write.Create != nil && write.Create.RequireAbsence && s.absence.state == s && s.absence.kind == Absent && slices.Contains(write.Create.Baseline, s.route)
}

func bindCreateBaseline(rule *CreateRule, receipts []DecisionEvidence, ids map[string]bool, scans map[DecisionRouteID]*inventoryScanState) bool {
	absent := false
	for _, required := range rule.Baseline {
		found := false
		pages := make(map[*decisionEvidenceState]bool)
		for _, receipt := range receipts {
			s := receipt.state
			if s.route != required {
				continue
			}
			found = true
			if s.absence != nil {
				absent = true
				continue
			}
			if s.scan == nil || scans[required] != nil && scans[required] != s.scan {
				return false
			}
			if pages[s] {
				return false
			}
			pages[s] = true
			scans[required] = s.scan
		}
		if !found {
			return false
		}
		if scan := scans[required]; scan != nil {
			if len(pages) != len(scan.pages) {
				return false
			}
			for _, page := range scan.pages {
				if !pages[page] {
					return false
				}
			}
			for id := range scan.ids {
				ids[id] = true
			}
		}
	}
	return !rule.RequireAbsence || absent
}

type waitKey struct {
	route DecisionRouteID
	url   string
}

func (l *targetLockState) waitDescriptor(request *DecisionRequest) (DecisionRequest, bool) {
	if l.publication == nil {
		return DecisionRequest{}, false
	}
	row, ok := l.routes[request.Route]
	if !ok || row.NeedsGuard || row.Create != nil || row.Policy != l.policy {
		return DecisionRequest{}, false
	}
	target := l.request.Target
	if target.ResourceID == "" && l.route.Create != nil {
		if l.createdID != "" {
			target.ResourceID = l.createdID
		} else if !l.route.Create.IDFromInventory || !slices.Contains(l.route.Create.IDRoutes, request.Route) {
			return DecisionRequest{}, false
		}
	}
	if !reflect.DeepEqual(request.Target, target) {
		return DecisionRequest{}, false
	}
	key := waitKey{route: request.Route, url: request.URL}
	if prior, ok := l.waits[key]; ok {
		return prior, true
	}
	pages := 0
	for existing := range l.waits {
		if existing.route == request.Route {
			pages++
		}
	}
	if pages >= max(1, row.MaxPages) {
		return DecisionRequest{}, false
	}
	if l.waits == nil {
		l.waits = make(map[waitKey]DecisionRequest)
	}
	frozen := *request
	frozen.Target.ParentIDs = slices.Clone(request.Target.ParentIDs)
	frozen.Selectors = slices.Clone(request.Selectors)
	frozen.SourceSlots = cloneSourceSlots(request.SourceSlots)
	l.waits[key] = frozen
	return frozen, true
}

func (l *targetLockState) uniqueNewID(baseline, after InventoryScan, selected, accept *decisionEvidenceState, value string) bool {
	if accept.sequence == 0 || selected == accept || after.state == nil || baseline.state == nil || l.baselineScans[after.state.route] != baseline.state || !slices.Contains(l.route.Create.IDRoutes, after.state.route) {
		return false
	}
	row, found := after.state.rows[selected]
	if !found || !row[value] {
		return false
	}
	for _, p := range after.state.pages {
		if p == accept || l.baseline[p] || p.scope != l.scope || p.policy != l.policy || p.identity != l.identity || p.credential != l.credential || !reflect.DeepEqual(p.target, l.request.Target) || p.publication == nil || p.publication.dispatchSequence <= accept.sequence || p.sequence <= accept.sequence {
			return false
		}
	}
	fresh := 0
	for id := range after.state.ids {
		if !baseline.state.ids[id] {
			fresh++
			if id != value {
				return false
			}
		}
	}
	return fresh == 1
}
