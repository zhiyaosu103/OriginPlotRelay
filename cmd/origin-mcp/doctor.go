package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"origin-mcp/pkg/bridge"
	"origin-mcp/pkg/daemon"
	"time"
)

// Diagnose the two independent hops. Never print handshake tokens or allowed paths.
func doctor(client *bridge.Client, address string, timeout time.Duration, out *json.Encoder) error {
	if err := daemon.LoopbackEndpoint(address, false); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	report := map[string]any{"version": daemon.Version, "address": address, "daemon": "unreachable", "bridge": "unavailable"}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/healthz", nil)
	if err != nil {
		return err
	}
	transport := &http.Transport{DisableKeepAlives: true}
	httpClient := &http.Client{Transport: transport, Timeout: 1500 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if res, e := httpClient.Do(req); e == nil {
		defer res.Body.Close()
		var status daemon.Health
		report["daemon"] = "unexpected_listener"
		if res.StatusCode == 200 && json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&status) == nil && status.Service == "OriginPlotRelay" {
			report["listener"] = status
			report["daemon"] = "version_mismatch"
			if status.Version == daemon.Version {
				report["daemon"] = "ready"
			}
		}
	}
	var origin struct {
		PID     int    `json:"origin_pid"`
		Version string `json:"bridge_version"`
	}
	if e := client.Call(ctx, "ping", nil, &origin); e == nil {
		report["origin_pid"] = origin.PID
		report["bridge"] = "version_mismatch"
		if origin.Version == daemon.Version {
			report["bridge"] = "ready"
		}
	} else {
		var b *bridge.Error
		if errors.As(e, &b) {
			report["bridge"] = b.Code
		}
	}
	if err := out.Encode(report); err != nil {
		return err
	}
	if report["daemon"] != "ready" || report["bridge"] != "ready" {
		return errors.New("check the daemon and Bridge statuses above")
	}
	return nil
}
