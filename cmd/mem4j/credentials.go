package main

import (
	"fmt"
	"os"
	"path/filepath"
)

func defaultCredentialsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "mem4j", ".secrets", "neo4j.txt"), nil
}
