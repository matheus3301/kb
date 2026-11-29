// Package skills bundles the version-matched CLI skill without network access.
package skills

import "embed"

// KnowledgeBase contains the complete CLI skill and its references.
//
//go:embed knowledge-base/SKILL.md knowledge-base/references/*.md
var KnowledgeBase embed.FS
