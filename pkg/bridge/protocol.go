package bridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"
	"unicode/utf8"
)

const (
	protocolVersion = 2
	maxFrameBytes   = 1 << 20
)

type LeaseInfo struct {
	Host       string    `json:"host"`
	Port       int       `json:"port"`
	OriginPID  int       `json:"origin_pid"`
	Generation string    `json:"generation"`
	LeaseID    string    `json:"lease_id"`
	UpdatedAt  time.Time `json:"updated_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

type lease struct {
	LeaseInfo
	HandshakeVersion int    `json:"handshake_version"`
	ProtocolVersion  int    `json:"protocol_version"`
	Token            string `json:"token"`
}

func (l lease) sameSession(other lease) bool {
	return l.Generation == other.Generation && l.LeaseID == other.LeaseID
}

type request struct {
	Version    int             `json:"v"`
	ID         string          `json:"id"`
	Token      string          `json:"token"`
	Generation string          `json:"generation"`
	LeaseID    string          `json:"lease_id"`
	Method     string          `json:"method"`
	Params     json.RawMessage `json:"params"`
}

type response struct {
	Version    int             `json:"v"`
	ID         string          `json:"id"`
	Generation string          `json:"generation"`
	LeaseID    string          `json:"lease_id"`
	OK         *bool           `json:"ok"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      *Error          `json:"error,omitempty"`
}

type Error struct {
	Code        string   `json:"code"`
	Message     string   `json:"message"`
	Recoverable bool     `json:"recoverable"`
	NextActions []string `json:"next_actions"`
	RequestID   string   `json:"-"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func decodeObject(data []byte, dest any) error {
	if !utf8.Valid(data) {
		return errors.New("invalid UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	first, err := d.Token()
	if err != nil || first != json.Delim('{') {
		return errors.New("expected JSON object")
	}
	if err := checkJSON(d, '{', 1); err != nil {
		return err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected input after JSON object")
	}
	return json.Unmarshal(data, dest)
}

func checkJSON(d *json.Decoder, start json.Delim, depth int) error {
	if depth > 64 {
		return errors.New("JSON nesting limit exceeded")
	}
	keys := make(map[string]struct{})
	for d.More() {
		if start == '{' {
			key, err := d.Token()
			if err != nil {
				return err
			}
			name := key.(string)
			if _, exists := keys[name]; exists {
				return errors.New("duplicate JSON key")
			}
			keys[name] = struct{}{}
		}
		value, err := d.Token()
		if err != nil {
			return err
		}
		if delim, ok := value.(json.Delim); ok {
			if err := checkJSON(d, delim, depth+1); err != nil {
				return err
			}
		}
	}
	_, err := d.Token()
	return err
}
