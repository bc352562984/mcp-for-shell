// Package contracts embeds the same JSON files imported by the Node backend.
package contracts

import (
	_ "embed"
	"encoding/json"
)

//go:embed tools.json
var Tools string

//go:embed mcp-tools.json
var MCPTools string

//go:embed policy.json
var Policy string

// Decode checks a build-time contract at startup, before requests are served.
func Decode[T any](document string) T {
	var value T
	if err := json.Unmarshal([]byte(document), &value); err != nil {
		panic(err)
	}
	return value
}
