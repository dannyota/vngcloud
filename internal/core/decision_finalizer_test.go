package core

import (
	"errors"
	"testing"

	"danny.vn/vngcloud/internal/transport"
)

func TestFinalizeSnapshotClearsRevokedDecision(t *testing.T) {
	for _, sent := range []bool{false, true} {
		var err error
		cleared := false
		if !FinalizeSnapshot("test", transport.ErrDecisionRevoked, sent, &err, func() { cleared = true }) || !cleared || !errors.Is(err, transport.ErrDecisionRevoked) || errors.Is(err, ErrNotSettled) != sent {
			t.Fatalf("sent=%v cleared=%v error=%v", sent, cleared, err)
		}
	}
}

func TestFinalizeRevokedDeletionIsUnsettled(t *testing.T) {
	out := struct{ Deleted bool }{Deleted: true}
	var err error
	if !FinalizeSnapshot("vks.DeleteCluster", transport.ErrDecisionRevoked, true, &err, func() { out.Deleted = false }) {
		t.Fatal("revocation was not finalized")
	}
	if out.Deleted || !errors.Is(err, ErrNotSettled) || !errors.Is(err, transport.ErrDecisionRevoked) {
		t.Fatalf("deleted = %v, error = %v", out.Deleted, err)
	}
}
