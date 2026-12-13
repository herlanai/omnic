//go:build !purego && !race

package omnison

// asciiBlocks returns the length of the clean prefix in complete 64-byte blocks.
//
//go:noescape
func asciiBlocks(b []byte) int
