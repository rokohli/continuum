package main

import "continuum/internal/execengine"

type codingEvent = execengine.CodingEvent

func normalizeCodingEvent(line string) (codingEvent, error) {
	return execengine.NormalizeCodingEvent(line)
}
