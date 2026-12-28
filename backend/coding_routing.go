package main

import (
	"continuum/internal/core"
	"continuum/internal/execengine"
)

type codingProviderStatus = core.CodingProviderStatus

func chooseCodingProvider(intent, override string, candidates []codingProviderStatus) (string, error) {
	return execengine.ChooseCodingProvider(intent, override, candidates)
}

func chooseCodingFallback(intent, previous string, definitelyNotStarted bool, approved []codingProviderStatus) (string, error) {
	return execengine.ChooseCodingFallback(intent, previous, definitelyNotStarted, approved)
}
