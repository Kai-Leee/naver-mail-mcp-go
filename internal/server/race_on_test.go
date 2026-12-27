//go:build race

package server

import "time"

// The race detector slows regexp matching by more than an order of magnitude.
const htmlTimeLimit = 60 * time.Second
