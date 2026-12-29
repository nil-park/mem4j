package graph

import (
	"crypto/rand"
	"fmt"
)

const (
	shortIDAlphabet = "abcdefghijklmnopqrstuvwxyz234567"
	shortIDLength   = 10
)

func generateShortID() (string, error) {
	var raw [7]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate short id: %w", err)
	}
	var bits uint64
	for _, b := range raw {
		bits = (bits << 8) | uint64(b)
	}
	out := make([]byte, shortIDLength)
	for i := range out {
		out[i] = shortIDAlphabet[bits&31]
		bits >>= 5
	}
	return string(out), nil
}
