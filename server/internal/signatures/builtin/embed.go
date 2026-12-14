// Package builtin holds the forms of the built-in signatures (Phase 14
// M3; decision 31 of the M3 contract): a small set for Kubernetes itself
// and for node exporter, which the console makes at start, once each, in
// Pilot, and leaves as they are once a SuperAdmin edits or retires them
// (signatures.Service.EnsureBuiltin). target.not-scraped, M2's, is
// signatures.BuiltinTargetForm.
package builtin

import "embed"

// Forms are the forms, one file a signature, named after its check.
//
//go:embed *.sig
var Forms embed.FS
