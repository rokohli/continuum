package main

import (
	"context"

	"continuum/internal/actions"
)

func (a *app) verifyGmailSent(ctx context.Context, account, tok string, r runRecord) (effect, error) {
	eff, err := a.actions().VerifyGmailSent(ctx, account, tok, r)
	return fromActionsEffect(eff), err
}

func matchesSentMail(m gmailMessage, r runRecord) bool {
	return actions.MatchesSentMail(m, r)
}
