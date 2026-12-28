package siwc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/nil-park/mem4j/internal/localfile"
)

// fileStore lets the tests check what is saved and share it between clients.
type fileStore struct {
	path         string
	lockMaxWait  time.Duration
	lockStaleAge time.Duration
}

func (s fileStore) Load(context.Context) (Credentials, bool, error) {
	return LoadCredentials(s.path)
}

func (s fileStore) Save(_ context.Context, creds Credentials) error {
	return saveCredentials(s.path, creds)
}

func (s fileStore) Replace(ctx context.Context, creds Credentials) error {
	return s.Save(ctx, creds)
}

func (s fileStore) Lock(ctx context.Context) (func(), error) {
	return localfile.AcquireLockContext(ctx, s.path, s.lockMaxWait, s.lockStaleAge)
}

func NewClient(credsPath string) *Client {
	return NewClientWithStore(fileStore{
		path:         credsPath,
		lockMaxWait:  15 * time.Second,
		lockStaleAge: time.Minute,
	})
}

func LoadCredentials(path string) (Credentials, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Credentials{}, false, nil
		}
		return Credentials{}, false, fmt.Errorf("read siwc credentials: %w", err)
	}
	var creds Credentials
	if err := json.Unmarshal(raw, &creds); err != nil {
		return Credentials{}, true, fmt.Errorf("parse siwc credentials: %w", err)
	}
	return creds, true, nil
}

func saveCredentials(path string, creds Credentials) error {
	return localfile.WriteJSONAtomic(path, ".siwc-*.tmp", creds)
}
