//go:build !race

package server

import "time"

const htmlTimeLimit = 5 * time.Second // quadratic work on 1 MiB takes far longer; leaves room for slow CI
