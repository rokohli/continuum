package main

import (
	"context"

	"continuum/internal/memory"

	"github.com/jackc/pgx/v5"
)

type searchEntity = memory.SearchEntity
type searchContext = memory.SearchContext

func (a *app) resolveSearchContext(ctx context.Context, owner, question, selected, recent string) (searchContext, error) {
	return a.mem().ResolveSearchContext(ctx, owner, question, selected, recent)
}

func resolveSearchContext(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, owner, question, selected, recent string) (searchContext, error) {
	return memory.ResolveSearchContext(ctx, db, owner, question, selected, recent)
}
