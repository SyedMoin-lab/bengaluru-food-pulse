// Package migrations embeds the goose SQL migrations so the server binary
// applies them at startup without needing the source tree.
//
// Version ranges keep parallel work from colliding:
//
//	00001-00009 foundation (phase 1)
//	00010-00019 collection (phase 2, connectors and fetch jobs)
//	00020-00029 processing (phase 2, pipeline and matching)
//	00030-00039 LLM layer (phase 3)
//	00040-00049 planner, API and events (phase 3)
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
