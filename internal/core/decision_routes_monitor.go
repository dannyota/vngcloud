package core

import (
	"net/http"

	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/transport"
)

const (
	// DecisionSyntheticGet identifies the synthetic quota read.
	DecisionSyntheticGet transport.DecisionRouteID = "monitor.synthetic.get"
	// DecisionSyntheticDelete identifies the synthetic quota deletion.
	DecisionSyntheticDelete transport.DecisionRouteID = "monitor.synthetic.delete"
	// DecisionEmailQuotaGet identifies the email quota read.
	DecisionEmailQuotaGet transport.DecisionRouteID = "monitor.email.get"
	// DecisionEmailQuotaDelete identifies the email quota deletion.
	DecisionEmailQuotaDelete transport.DecisionRouteID = "monitor.email.delete"
	// DecisionSMSQuotaGet identifies the SMS quota read.
	DecisionSMSQuotaGet transport.DecisionRouteID = "monitor.sms.get"
	// DecisionSMSQuotaDelete identifies the SMS quota deletion.
	DecisionSMSQuotaDelete transport.DecisionRouteID = "monitor.sms.delete"

	// AbsenceSyntheticQuota names the synthetic quota absence rule.
	AbsenceSyntheticQuota = "monitor.synthetic.absent"
	// AbsenceEmailQuota names the email quota absence rule.
	AbsenceEmailQuota = "monitor.email.absent"
	// AbsenceSMSQuota names the SMS quota absence rule.
	AbsenceSMSQuota = "monitor.sms.absent"

	monitorAbsenceBodyLimit = 1 << 10
)

func monitorQuotaAbsence(kind string) func(int, string, []byte, transport.DecisionTarget) transport.AbsenceMatch {
	want := "Not found " + kind + " quota"
	return func(status int, _ string, body []byte, _ transport.DecisionTarget) transport.AbsenceMatch {
		if status != http.StatusNotFound {
			return transport.NoAbsence
		}
		if len(body) == 0 || len(body) > monitorAbsenceBodyLimit {
			return transport.AbsenceCandidate
		}
		var parsed struct {
			Message string `json:"message"`
		}
		if jsonresponse.DecodeExact(body, &parsed, jsonresponse.ExactSchema{Required: []string{"message"}}) != nil || parsed.Message != want {
			return transport.AbsenceCandidate
		}
		return transport.Absent
	}
}

func addMonitorDecisionRoutes(table map[transport.DecisionRouteID]transport.DecisionRoute, region, base string) {
	callerProbe := []transport.ProbeKind{transport.CallerProbe}
	match := func(kind, method string) func(transport.DecisionTarget, *http.Request) bool {
		return func(target transport.DecisionTarget, req *http.Request) bool {
			return base != "" && target.Product == routes.ProductMonitor && target.Region == region && target.ResourceID == "" && len(target.ParentIDs) == 0 && matchDecisionURL(req, method, base+"billing-api/v1/"+kind+"/quota")
		}
	}
	for _, row := range []struct {
		kind, absence string
		get, del      transport.DecisionRouteID
	}{
		{"synthetic", AbsenceSyntheticQuota, DecisionSyntheticGet, DecisionSyntheticDelete},
		{"email", AbsenceEmailQuota, DecisionEmailQuotaGet, DecisionEmailQuotaDelete},
		{"sms", AbsenceSMSQuota, DecisionSMSQuotaGet, DecisionSMSQuotaDelete},
	} {
		table[row.get] = transport.DecisionRoute{Match: match(row.kind, http.MethodGet), Policy: transport.VerifyPrincipal, Probes: callerProbe, Absence: &transport.AbsenceRule{Name: row.absence, Match: monitorQuotaAbsence(row.kind)}}
		table[row.del] = transport.DecisionRoute{Match: match(row.kind, http.MethodDelete), Policy: transport.VerifyPrincipal, Probes: callerProbe, NeedsGuard: true, Once: true, EmptySuccess: []int{http.StatusNoContent}}
	}
}
