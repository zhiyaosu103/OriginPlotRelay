package state

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Target identifies a bounded result in Origin or a file checked by the daemon.
type Target struct {
	Kind      string `json:"kind"`
	Path      string `json:"path,omitempty"`
	Book      string `json:"book,omitempty"`
	SheetName string `json:"sheet_name,omitempty"`
	Sheet     int    `json:"sheet,omitempty"`
	Graph     string `json:"graph,omitempty"`
	Rows      int    `json:"rows,omitempty"`
	Cols      int    `json:"cols,omitempty"`
	Project   string `json:"project,omitempty"`
}

type Reference struct {
	Target     Target
	Generation string
	Lease      string
}

type entry struct {
	owner *mcp.ServerSession
	ref   Reference
	until time.Time
}

type Registry struct {
	mu    sync.Mutex
	items map[string]entry
}

func (r *Registry) Issue(owner *mcp.ServerSession, ref Reference) (string, string) {
	var secret [16]byte
	rand.Read(secret[:])
	handle := hex.EncodeToString(secret[:])
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.items == nil {
		r.items = make(map[string]entry)
	}
	var oldestKey string
	var oldest time.Time
	for key, item := range r.items {
		if !now.Before(item.until) {
			delete(r.items, key)
		} else if oldest.IsZero() || item.until.Before(oldest) {
			oldestKey, oldest = key, item.until
		}
	}
	if len(r.items) >= 256 {
		delete(r.items, oldestKey)
	}
	r.items[handle] = entry{owner, ref, now.Add(10 * time.Minute)}
	return "ref:" + ref.Target.Kind + ":" + handle, "origin://state/" + handle
}

func (r *Registry) Resolve(owner *mcp.ServerSession, id string) (Reference, bool) {
	var expectedKind string
	if strings.HasPrefix(id, "ref:") {
		kind, handle, ok := strings.Cut(strings.TrimPrefix(id, "ref:"), ":")
		if !ok || kind == "" {
			return Reference{}, false
		}
		expectedKind, id = kind, handle
	}
	if len(id) != 32 {
		return Reference{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	item, ok := r.items[id]
	if !ok || item.owner != owner || !time.Now().Before(item.until) ||
		expectedKind != "" && item.ref.Target.Kind != expectedKind {
		return Reference{}, false
	}
	return item.ref, true
}
