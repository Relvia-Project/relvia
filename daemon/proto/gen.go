// SPDX-License-Identifier: GPL-3.0-or-later

// Package pb holds the peer wire protocol: the .proto definitions and the
// Go code generated from them. Regenerate after editing a .proto file with
//
//	go generate ./proto
//
// buf compiles the definitions in pure Go, so protoc isn't needed.
package pb

//go:generate go run github.com/bufbuild/buf/cmd/buf@v1.66.0 generate
