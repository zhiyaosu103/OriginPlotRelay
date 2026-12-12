package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

type TaskStatus struct {
	ID              string          `json:"task_id"`
	State           string          `json:"state"`
	Result          json.RawMessage `json:"result,omitempty"`
	Error           *Error          `json:"error,omitempty"`
	CancelRequested bool            `json:"cancel_requested,omitempty"`
}

func (c *Client) SubmitTask(ctx context.Context, method string, params any) (TaskStatus, error) {
	var task TaskStatus
	err := c.Call(ctx, "submit_task", map[string]any{"method": method, "params": params}, &task)
	return task, err
}

func (c *Client) CancelTask(ctx context.Context, id string) (TaskStatus, error) {
	var task TaskStatus
	err := c.Call(ctx, "cancel_task", map[string]string{"task_id": id}, &task)
	return task, err
}

func (c *Client) WaitTask(ctx context.Context, id string, interval time.Duration) (TaskStatus, error) {
	if id == "" || interval <= 0 {
		return TaskStatus{}, errors.New("task ID and a positive polling interval are required")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		var task TaskStatus
		if err := c.Call(ctx, "task_status", map[string]string{"task_id": id}, &task); err != nil {
			return task, err
		}
		switch task.State {
		case "completed", "failed", "cancelled":
			return task, nil
		case "queued", "running":
		default:
			return task, errors.New("unrecognized bridge task state")
		}
		select {
		case <-ctx.Done():
			return task, ctx.Err()
		case <-ticker.C:
		}
	}
}
