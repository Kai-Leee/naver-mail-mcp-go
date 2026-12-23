//go:build race

package main

import "time"

// The race detector slows regexp matching by more than an order of magnitude.
const htmlTimeLimit = 60 * time.Second
