// Package api embeds the OpenAPI contract so the server can publish it.
package api

import _ "embed"

// Spec is the contents of openapi.yaml.
//
//go:embed openapi.yaml
var Spec []byte
