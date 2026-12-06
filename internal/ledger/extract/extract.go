// Package extract turns one line or one sidecar into events; pure, no I/O.
package extract

import (
	"errors"
)

// ErrSidecar is returned for a body that is not one JSON object.
var ErrSidecar = errors.New("sidecar-malformed")
