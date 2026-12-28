package siwc

import (
	"context"
	"time"

	"github.com/nil-park/mem4j/internal/localfile"
)

// Store keeps one sign-in state. Lock serializes read-modify-write sequences;
// Load may run while another caller holds the lock.
type Store interface {
	Load(ctx context.Context) (creds Credentials, exists bool, err error)
	Save(ctx context.Context, creds Credentials) error
	Lock(ctx context.Context) (unlock func(), err error)
}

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

func (s fileStore) Lock(ctx context.Context) (func(), error) {
	return localfile.AcquireLockContext(ctx, s.path, s.lockMaxWait, s.lockStaleAge)
}

func (c *Client) withLock(ctx context.Context, fn func() error) error {
	unlock, err := c.store.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}
