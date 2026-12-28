package main

import "context"

func (a *app) verifyGmailDraft(ctx context.Context, account, tok string, r runRecord) (effect, error) {
	eff, err := a.actions().VerifyGmailDraft(ctx, account, tok, r)
	return fromActionsEffect(eff), err
}
