//go:build !unix

package store

func keepOwner(path, tmp string) {}
