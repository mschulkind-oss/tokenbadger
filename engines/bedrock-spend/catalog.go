// Package bedrockspend contains the single sourced price catalog.
package bedrockspend

import _ "embed"

// Catalog is shared with the Python reference; no generated rate copy is used.
//
//go:embed catalog.json
var Catalog []byte
