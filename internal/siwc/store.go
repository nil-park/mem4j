package siwc

import "context"

// Store keeps one sign-in state. Lock serializes read-modify-write sequences;
// Load may run while another caller holds the lock.
type Store interface {
	Load(ctx context.Context) (creds Credentials, exists bool, err error)
	Save(ctx context.Context, creds Credentials) error
	// Replace saves credentials whose previous tokens no longer work, so a store
	// may keep using them from memory when they cannot be written.
	Replace(ctx context.Context, creds Credentials) error
	Lock(ctx context.Context) (unlock func(), err error)
}

func (c *Client) withLock(ctx context.Context, fn func() error) error {
	unlock, err := c.store.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}
