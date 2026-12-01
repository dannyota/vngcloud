package transport

import "context"

// CommitDecisionProject checks project continuity and commits under the scope lock.
func (s *CredentialScope) CommitDecisionProject(ctx context.Context, identity VerifiedIdentity, sources []Source, commit func([]string) error) error {
	if s == nil || s != CredentialScopeOf(ctx) || commit == nil {
		return errDecisionUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.decisionRevoked {
		return ErrDecisionRevoked
	}
	if s.exhausted {
		return ErrCredentialLimit
	}
	if s.redactionFailed {
		return ErrRedactionLimit
	}
	if s.decisionProjectBound && (s.decisionProject.Principal != identity.Principal || s.decisionProject.Project != identity.Project || s.decisionProject.ProjectUserID != identity.ProjectUserID) {
		return errDecisionUnavailable
	}
	for _, source := range sources {
		if source.state == nil || source.state.receipt == nil || source.state.receipt.scope != s || source.state.receipt.identity != identity {
			return errDecisionUnavailable
		}
		retained, ok := source.state.receipt.fields[source.state.field]
		if !ok || !screenSource(s, retained.raw, retained.text, retained.canonical) {
			return errDecisionUnavailable
		}
	}
	if err := commit(s.values); err != nil {
		return err
	}
	s.decisionProject, s.decisionProjectBound = identity, true
	return nil
}
