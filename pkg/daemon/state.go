package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"origin-mcp/pkg/bridge"
	"origin-mcp/pkg/catalog"
)

type stateEntry struct {
	owner  *mcp.ServerSession
	expiry time.Time
	data   json.RawMessage
	task   string
	lease  bridge.LeaseInfo
}

type stateStore struct {
	mu    sync.Mutex
	items map[string]stateEntry
}

func (s *stateStore) put(entry stateEntry) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	var oldestKey string
	var oldest time.Time
	for key, item := range s.items {
		if !now.Before(item.expiry) {
			delete(s.items, key)
		} else if oldest.IsZero() || item.expiry.Before(oldest) {
			oldestKey, oldest = key, item.expiry
		}
	}
	if len(s.items) >= 64 {
		delete(s.items, oldestKey)
	}
	var secret [16]byte
	rand.Read(secret[:])
	handle := hex.EncodeToString(secret[:])
	entry.expiry = now.Add(10 * time.Minute)
	s.items[handle] = entry
	return handle
}

func (s *stateStore) get(owner *mcp.ServerSession, handle string) (stateEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, found := s.items[handle]
	if found && !time.Now().Before(item.expiry) {
		delete(s.items, handle)
		found = false
	}
	return item, found && item.owner == owner
}

func (s *stateStore) setTaskResult(owner *mcp.ServerSession, handle string, data json.RawMessage) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, found := s.items[handle]
	if !found || item.owner != owner || item.task == "" || !time.Now().Before(item.expiry) {
		return false
	}
	item.data = data
	s.items[handle] = item
	return true
}

func (s *stateStore) read(_ context.Context, owner *mcp.ServerSession, handle string) (json.RawMessage, error) {
	item, ok := s.get(owner, handle)
	if !ok || len(item.data) == 0 {
		return nil, catalog.ErrNotFound
	}
	return item.data, nil
}
