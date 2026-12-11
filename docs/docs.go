// Package docs embeds the user guides, so Angelo answers from the same text people read.
package docs

import "embed"

// Guides are the guides for people who use and run KubePhos. Development notes and
// reviews stay out: they are for the people who change it.
//
//go:embed architecture.md autoscaler-controller.md experiments.md installation.md
var Guides embed.FS
