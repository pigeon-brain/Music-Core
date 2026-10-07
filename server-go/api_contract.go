package main

import _ "embed"

// The original public contract is generated with explicit synthetic Settings.
// Serving it requires no Python runtime and does not expose server configuration.
// This describes compatibility targets, not a claim that migration is complete.
//
//go:embed schema/api_contract.json
var originalAPIContract []byte
