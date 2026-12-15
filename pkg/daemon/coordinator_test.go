package daemon

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCoordinatorSerializesClients(t *testing.T) {
	s := httptest.NewServer(Coordinator())
	defer s.Close()
	addr := strings.TrimPrefix(s.URL, "http://")
	first, err := reserve(t.Context(), addr)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		release, err := reserve(t.Context(), addr)
		if err == nil {
			release()
		}
		done <- err
	}()
	select {
	case err := <-done:
		first()
		t.Fatalf("overlap: %v", err)
	case <-time.After(80 * time.Millisecond):
	}
	first()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		s.CloseClientConnections()
		t.Fatal("slot not released")
	}
}
