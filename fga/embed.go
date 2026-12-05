// Package fgamodel embeds the OpenFGA authorization model so binaries and
// tests can sync it without reading the source tree.
package fgamodel

import _ "embed"

// ModelJSON is the compiled OpenFGA schema 1.1 authorization model.
//
//go:embed model.json
var ModelJSON []byte

// ModelDSL is the human-readable OpenFGA DSL source of ModelJSON.
//
//go:embed model.fga
var ModelDSL string
