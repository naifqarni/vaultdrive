//go:build !unix

package server

// diskSpace is not measured outside Unix.
func diskSpace(string) (free, total int64) { return 0, 0 }
