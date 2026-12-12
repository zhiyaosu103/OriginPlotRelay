package bridge

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func listenTest(t *testing.T, generation string) (net.Listener, lease) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	now := time.Now().UTC()
	return listener, lease{
		LeaseInfo: LeaseInfo{
			Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, OriginPID: 1,
			Generation: generation, LeaseID: generation + "-lease", UpdatedAt: now, ExpiresAt: now.Add(time.Minute),
		},
		Token: base64.RawURLEncoding.EncodeToString(make([]byte, 32)), HandshakeVersion: 2, ProtocolVersion: 2,
	}
}

func writeTestLease(path string, l lease) error {
	data, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

func acceptRequest(listener net.Listener) (net.Conn, request, error) {
	var req request
	conn, err := listener.Accept()
	if err != nil {
		return nil, req, err
	}
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err == nil {
		err = json.Unmarshal(line, &req)
	}
	if err != nil {
		_ = conn.Close()
		return nil, req, err
	}
	return conn, req, nil
}

func answer(conn net.Conn, req request, remoteErr *Error) error {
	defer conn.Close()
	ok := remoteErr == nil
	r := response{
		Version: 2, ID: req.ID, Generation: req.Generation, LeaseID: req.LeaseID,
		OK: &ok, Error: remoteErr,
	}
	if ok {
		r.Result = json.RawMessage(`{"called":true}`)
	}
	return json.NewEncoder(conn).Encode(r)
}

func testClient(t *testing.T, l lease) (*Client, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bridge.json")
	if err := writeTestLease(path, l); err != nil {
		t.Fatal(err)
	}
	client, err := New(path, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return client, path
}

func TestClientResendsSameRequestOnConnectionLoss(t *testing.T) {
	listener, l := listenTest(t, "one")
	client, _ := testClient(t, l)
	type result struct {
		first, second request
		err           error
	}
	done := make(chan result, 1)
	go func() {
		firstConn, first, err := acceptRequest(listener)
		if err != nil {
			done <- result{err: err}
			return
		}
		_ = firstConn.Close()
		secondConn, second, err := acceptRequest(listener)
		if err == nil {
			err = answer(secondConn, second, nil)
		}
		done <- result{first, second, err}
	}()
	if err := client.Call(context.Background(), "create_worksheet", map[string]int{"size": 3}, nil); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.err != nil || r.first.ID == "" || r.first.ID != r.second.ID ||
		string(r.first.Params) != string(r.second.Params) {
		t.Fatalf("request replay did not preserve its identity: %v", r.err)
	}
}

func TestClientRereadsNewGeneration(t *testing.T) {
	oldListener, oldLease := listenTest(t, "old")
	newListener, newLease := listenTest(t, "new")
	client, path := testClient(t, oldLease)
	done := make(chan error, 1)
	go func() {
		conn, req, err := acceptRequest(oldListener)
		if err == nil {
			defer conn.Close()
			if err = writeTestLease(path, newLease); err == nil {
				err = answer(conn, req, &Error{Code: "generation_mismatch", Message: "expired"})
			}
		}
		if err == nil {
			conn, req, err = acceptRequest(newListener)
			if err == nil {
				err = answer(conn, req, nil)
				if req.Generation != newLease.Generation || req.LeaseID != newLease.LeaseID {
					err = errors.New("request did not pick up the new lease")
				}
			}
		}
		done <- err
	}()
	if err := client.Call(context.Background(), "ping", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestClientDoesNotRepeatAmbiguousWriteInNewGeneration(t *testing.T) {
	oldListener, oldLease := listenTest(t, "old")
	newListener, newLease := listenTest(t, "new")
	client, path := testClient(t, oldLease)
	done := make(chan error, 1)
	go func() {
		conn, _, err := acceptRequest(oldListener)
		if err == nil {
			err = writeTestLease(path, newLease)
			_ = conn.Close()
		}
		done <- err
	}()
	err := client.Call(context.Background(), "create_worksheet", nil, nil)
	var bridgeErr *Error
	if !errors.As(err, &bridgeErr) || bridgeErr.Code != "outcome_unknown" {
		t.Fatalf("ambiguous write: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := newListener.(*net.TCPListener).SetDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if conn, err := newListener.Accept(); err == nil {
		_ = conn.Close()
		t.Fatal("ambiguous write reached the replacement bridge")
	}
}

func TestCallInSessionRejectsLeaseReplacementBeforeSend(t *testing.T) {
	_, admitted := listenTest(t, "admitted")
	replacement, newer := listenTest(t, "newer")
	client, _ := testClient(t, newer)
	err := client.CallInSession(t.Context(), admitted.LeaseInfo, "create_worksheet", nil, nil)
	var bridgeErr *Error
	if !errors.As(err, &bridgeErr) || bridgeErr.Code != "generation_mismatch" {
		t.Fatalf("write was not rejected after lease change: %v", err)
	}
	if err := replacement.(*net.TCPListener).SetDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if conn, err := replacement.Accept(); err == nil {
		_ = conn.Close()
		t.Fatal("write reached the replacement Bridge")
	}
}

func TestDecodeObjectRejectsDuplicateKeys(t *testing.T) {
	for _, input := range []string{`{"v":2,"v":2}`, `{"result":{"id":1,"id":2}}`, `{"id":1}{}`} {
		var result map[string]any
		if decodeObject([]byte(input), &result) == nil {
			t.Fatalf("accepted invalid frame %s", input)
		}
	}
}
