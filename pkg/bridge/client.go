package bridge

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

type Client struct {
	path    string
	timeout time.Duration
}

func New(path string, timeout time.Duration) (*Client, error) {
	if path == "" {
		path = os.Getenv("ORIGIN_MCP_BRIDGE_HANDSHAKE")
		if path == "" {
			base := os.Getenv("LOCALAPPDATA")
			if base == "" {
				return nil, errors.New("LOCALAPPDATA is unset")
			}
			path = filepath.Join(base, "origin-mcp", "bridge.json")
		}
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("bridge handshake path must be absolute")
	}
	if timeout <= 0 {
		return nil, errors.New("bridge request timeout must be positive")
	}
	return &Client{path: path, timeout: timeout}, nil
}

func (c *Client) Status() (LeaseInfo, error) {
	l, err := c.readLease()
	return l.LeaseInfo, err
}

func (c *Client) readLease() (lease, error) {
	var l lease
	file, err := os.Open(c.path)
	if err != nil {
		return l, fmt.Errorf("read bridge handshake: %w", err)
	}
	defer file.Close()
	const maxHandshakeBytes = 16 << 10
	data, err := io.ReadAll(io.LimitReader(file, maxHandshakeBytes+1))
	if err != nil {
		return l, fmt.Errorf("read bridge handshake: %w", err)
	}
	if len(data) > maxHandshakeBytes || decodeObject(data, &l) != nil {
		return lease{}, errors.New("invalid bridge handshake JSON")
	}
	token, tokenErr := base64.RawURLEncoding.DecodeString(l.Token)
	if l.HandshakeVersion != protocolVersion || l.ProtocolVersion != protocolVersion ||
		l.Host != "127.0.0.1" || l.Port < 1 || l.Port > 65535 || l.OriginPID <= 0 ||
		tokenErr != nil || len(token) != 32 || l.Generation == "" || l.LeaseID == "" ||
		l.UpdatedAt.IsZero() || !l.ExpiresAt.After(l.UpdatedAt) {
		return lease{}, errors.New("invalid bridge handshake fields")
	}
	if !time.Now().Before(l.ExpiresAt) {
		return l, &Error{Code: "lease_expired", Message: "the bridge heartbeat has expired",
			Recoverable: true, NextActions: []string{"check Origin responsiveness"}}
	}
	return l, nil
}

func (c *Client) Call(ctx context.Context, method string, params any, result any) error {
	return c.call(ctx, nil, method, params, result)
}

// CallInSession prevents an operation admitted by a preflight check from moving to a new lease.
func (c *Client) CallInSession(ctx context.Context, expected LeaseInfo, method string, params any, result any) error {
	return c.call(ctx, &expected, method, params, result)
}

func (c *Client) call(ctx context.Context, expected *LeaseInfo, method string, params any, result any) error {
	if method == "" {
		return errors.New("bridge method is required")
	}
	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return err
	}
	id := hex.EncodeToString(idBytes[:])
	raw, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("encode bridge parameters: %w", err)
	}
	if string(raw) == "null" {
		raw = []byte("{}")
	}
	if raw[0] != '{' {
		return errors.New("bridge parameters must be a JSON object")
	}
	if len(raw) >= maxFrameBytes {
		return errors.New("bridge request exceeds frame limit")
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	var uncertain *lease
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			lastErr = err
			break
		}
		l, err := c.readLease()
		if err != nil {
			lastErr = err
			continue
		}
		if uncertain != nil && !uncertain.sameSession(l) {
			break
		}
		if expected != nil && (l.Generation != expected.Generation || l.LeaseID != expected.LeaseID) {
			return &Error{Code: "generation_mismatch", Message: "the bridge session changed after preflight",
				Recoverable: true, NextActions: []string{"inspect Origin state before retrying"}}
		}
		r, sent, err := exchange(ctx, l, request{
			Version: protocolVersion, ID: id, Method: method, Params: raw,
			Token: l.Token, Generation: l.Generation, LeaseID: l.LeaseID,
		})
		if err != nil {
			lastErr = err
			if sent {
				uncertain = &l
			}
			continue
		}
		if r.Error != nil {
			r.Error.RequestID = id
			switch r.Error.Code {
			case "generation_mismatch", "lease_expired", "unauthorized":
				lastErr = r.Error
				continue
			case "busy", "replay_unavailable":
				if uncertain != nil {
					lastErr = r.Error
					continue
				}
			}
			return r.Error
		}
		if result != nil {
			if err := json.Unmarshal(r.Result, result); err != nil {
				return fmt.Errorf("decode result for request %s: %w", id, err)
			}
		}
		return nil
	}
	if uncertain != nil {
		return &Error{Code: "outcome_unknown", Message: "the bridge may have executed this request",
			RequestID: id, NextActions: []string{"inspect Origin state before retrying"}}
	}
	return lastErr
}

func exchange(ctx context.Context, l lease, req request) (response, bool, error) {
	var r response
	frame, err := json.Marshal(req)
	if err != nil {
		return r, false, err
	}
	if len(frame)+1 > maxFrameBytes {
		return r, false, errors.New("bridge request exceeds frame limit")
	}
	frame = append(frame, '\n')
	dialer := net.Dialer{Timeout: time.Second}
	conn, err := dialer.DialContext(ctx, "tcp4", net.JoinHostPort(l.Host, strconv.Itoa(l.Port)))
	if err != nil {
		return r, false, fmt.Errorf("dial Origin bridge: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	_ = conn.SetWriteDeadline(deadline)
	n, err := conn.Write(frame)
	if err != nil {
		return r, n != 0, fmt.Errorf("write bridge request: %w", err)
	}
	_ = conn.SetReadDeadline(deadline)
	reader := bufio.NewReaderSize(conn, maxFrameBytes)
	data, err := reader.ReadSlice('\n')
	if err != nil {
		return r, true, fmt.Errorf("read bridge response: %w", err)
	}
	if err := decodeObject(data, &r); err != nil {
		return r, true, errors.New("invalid bridge response JSON")
	}
	if r.Version != protocolVersion || r.ID != req.ID || r.OK == nil {
		return r, true, errors.New("bridge response did not match the request")
	}
	if *r.OK && (r.Error != nil || len(r.Result) == 0 || r.Result[0] != '{') ||
		!*r.OK && (r.Error == nil || r.Error.Code == "" || r.Result != nil) {
		return r, true, errors.New("invalid bridge response envelope")
	}
	isRejection := r.Error != nil && (r.Error.Code == "unauthorized" ||
		r.Error.Code == "generation_mismatch" || r.Error.Code == "lease_expired")
	if !isRejection && (r.Generation != req.Generation || r.LeaseID != req.LeaseID) {
		return r, true, errors.New("bridge response lease did not match the request")
	}
	return r, true, nil
}
