// Package memory carries the files the binary installs.
package memory

import _ "embed"

// Skill is the memory skill; {{MEMORY}} stands for the binary's path.
//
//go:embed skills/memory/SKILL.md
var Skill string

// PiExtension is what Pi runs in place of hooks, which it has none of; it asks
// `memory hook pi` what to add. {{MEMORY_JS}} stands for the binary's path, as
// the inside of a JavaScript string.
//
//go:embed agents/pi/memory.ts
var PiExtension string

// OpencodeExtension is what OpenCode runs in place of hooks, which it has none
// of; it asks `memory hook opencode` what to add. {{MEMORY_JS}} as in [PiExtension].
//
//go:embed agents/opencode/memory.ts
var OpencodeExtension string
