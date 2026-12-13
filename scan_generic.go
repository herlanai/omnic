//go:build !arm64 || purego || race

package omnison

// Leave all bytes to the portable scanner.
func asciiBlocks([]byte) int { return 0 }
