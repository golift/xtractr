// Package fixtures holds archive files used by xtractr tests.
// Downstream tests can import this package to read the same files
// without looking up the module directory, which is empty under -mod=vendor.
package fixtures

import "embed"

// FS contains the fixture archives in this directory.
//
//go:embed *.rar *.7z *.7z.* *.Z *.iso
var FS embed.FS
