// Package calc provides the offline Factorio 2.1 + Space Age prototype data
// engine, exact single-recipe production ratio calculator, planet-aware
// topological production chain solver, and lossless blueprint string codec.
//
// Algorithm Attribution (MIT License):
// The dynamic inverted prototype indexing, lock-free `--dump-data` isolation,
// Factorio 2.1 ratio math (catalyst `ignored_by_productivity`, `shared_probability`,
// and beacon `profile` diminishing returns), planet-aware two-phase chain solver,
// and blueprint string codec are ported to pure Go stdlib from
// `factorio-mcp-server` by Aaron Biller (MIT License, Copyright (c) 2026 Aaron Biller).
package calc
