package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/zeront4e/umbralink/internal/protocol"
)

// ErrServiceNotificationUnsupported is returned when the connected server did
// not advertise service-notification support.
var ErrServiceNotificationUnsupported = errors.New("client: server does not support service notifications")

// ErrServiceNotificationTimeout is returned when the server did not answer a
// service notification request in time.
var ErrServiceNotificationTimeout = errors.New("client: service notification request timed out")

// ServiceNotificationRejectedError is a controlled rejection from the server
// (unknown/not-owned service, invalid restriction, etc.).
type ServiceNotificationRejectedError struct {
	Code   string
	Detail string
}

func (e *ServiceNotificationRejectedError) Error() string {
	if e.Detail != "" {
		return "client: service notification rejected: " + e.Detail
	}

	return "client: service notification rejected (" + e.Code + ")"
}

func newNotificationRequestID() (string, error) {
	var b [16]byte

	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}

	return hex.EncodeToString(b[:]), nil
}

// SendServiceNotification asks the server to fan out a notification for req's
// Service (which must be a service this client provides) to the authorized
// connected clients, optionally limited to req.OptionalClientRestriction.
func (c *Client) SendServiceNotification(ctx context.Context, req protocol.ServiceNotificationRequest) error {
	if !c.serverNotifications.Load() {
		return ErrServiceNotificationUnsupported
	}

	if req.RequestID == "" {
		id, err := newNotificationRequestID()

		if err != nil {
			return fmt.Errorf("service notification: %w", err)
		}

		req.RequestID = id
	}

	ch := make(chan protocol.ServiceNotificationResult, 1)

	c.notifyMu.Lock()
	c.pendingNotifications[req.RequestID] = ch
	c.notifyMu.Unlock()

	defer func() {
		c.notifyMu.Lock()
		delete(c.pendingNotifications, req.RequestID)
		c.notifyMu.Unlock()
	}()

	data, err := protocol.EncodeJSON(&req)

	if err != nil {
		return fmt.Errorf("service notification: %w", err)
	}

	if err := c.sendControl(protocol.TypeServiceNotify, data); err != nil {
		return err
	}

	waitCtx := ctx
	cancel := func() {}

	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		waitCtx, cancel = context.WithTimeout(ctx, 10*time.Second)
	}

	defer cancel()

	select {
	case res := <-ch:
		if res.OK {
			return nil
		}

		return &ServiceNotificationRejectedError{Code: res.ErrorCode, Detail: res.Error}
	case <-waitCtx.Done():
		if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%w: %v", ErrServiceNotificationTimeout, waitCtx.Err())
		}

		return fmt.Errorf("service notification: %w", waitCtx.Err())
	case <-c.Done():
		return errors.New("client is not connected")
	}
}
