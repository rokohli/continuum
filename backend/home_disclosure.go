package main

import (
	"context"
	"time"

	"continuum/internal/home"
)

type hostedHomeStep = home.HostedStep
type homeCheckpoint = home.Checkpoint

func homeCheckpointBinding(owner string, in homeInput) string {
	return home.HomeCheckpointBinding(owner, in)
}

func (a *app) openHomeCheckpoint(owner string, cfg settings, in homeInput, now time.Time) (*homeCheckpoint, error) {
	return a.home().OpenHomeCheckpoint(owner, cfg, in, now)
}

func (a *app) hostedHomeInfer(ctx context.Context, owner string, cfg settings, in homeInput, state *homeCheckpoint, data map[string]any, step int) (homeChoice, *int, *homeReply, error) {
	return a.home().HostedHomeInfer(ctx, owner, cfg, in, state, data, step)
}
