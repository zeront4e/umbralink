//go:build !nogui

package ui

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/zeront4e/umbralink/internal/client"
	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/httpapi"
	"github.com/zeront4e/umbralink/internal/notify"
	"github.com/zeront4e/umbralink/internal/protocol"
)

func (a *App) registerSendServiceNotificationAction(reg *httpapi.Registry) {
	httpapi.Register(reg, httpapi.ActionSpec[httpapi.SendServiceNotificationRequest, httpapi.NoResponse]{
		Name:    "send-service-notification",
		Summary: "Broadcast a notification for one of this client's services to other clients that can access it.",
		Notes: "Requires a Bearer access token from this client's Settings HTTP API section. The service must be provided by " +
			"this client (configured for it on the server or announced from its My services). The server rate-limits delivery " +
			"to clients whose access rules allow the service. OptionalClientRestriction narrows recipients to the named clients " +
			"(each must still have access). The notification title is the service name, the icon is the service icon, and the " +
			"sound is the service sound (if set in the server UI) unless a receiving client overrides it locally. Receiving " +
			"clients can mute per service and enforce a local notification rate limit. Broadcasting does not count as tunnel activity.",
		SuccessStatus: http.StatusNoContent,
		Handle: func(ctx context.Context, req *httpapi.SendServiceNotificationRequest) (*httpapi.NoResponse, error) {
			if err := a.sendServiceNotification(ctx, req); err != nil {
				return nil, err
			}

			return &httpapi.NoResponse{}, nil
		},
	})
}

func invalidField(code, field, detail string) *httpapi.ProblemError {
	pe := httpapi.Unprocessable(code, detail)
	pe.Errors = []httpapi.FieldError{{Field: field, Code: code, Detail: detail}}

	return pe
}

func (a *App) sendServiceNotification(ctx context.Context, req *httpapi.SendServiceNotificationRequest) error {
	service := req.Service

	if err := config.ValidateName(service); err != nil {
		return invalidField("invalid-service", "service", err.Error())
	}

	if strings.TrimSpace(req.Message) == "" {
		return invalidField("invalid-message", "message", "message is required")
	}

	if utf8.RuneCountInString(req.Message) > notify.MaxMessageRunes {
		return invalidField("invalid-message", "message",
			"message too long (max "+strconv.Itoa(notify.MaxMessageRunes)+" characters)")
	}

	seen := make(map[string]bool, len(req.OptionalClientRestriction))

	for _, name := range req.OptionalClientRestriction {
		if err := config.ValidateName(name); err != nil {
			return invalidField("invalid-restriction", "optionalClientRestriction",
				"invalid client name in optionalClientRestriction: "+err.Error())
		}

		if seen[name] {
			return invalidField("invalid-restriction", "optionalClientRestriction",
				"duplicate client name in optionalClientRestriction: "+name)
		}

		seen[name] = true
	}

	a.mu.Lock()

	cl := a.cl
	selfName := ""

	if a.identity != nil {
		selfName = a.identity.Name
	} else if cl != nil {
		selfName = cl.Name()
	}

	connected := cl != nil && a.connected != nil && !a.reconnecting && !a.connecting
	a.mu.Unlock()

	if !connected {
		return httpapi.Unavailable("not-connected", "the client is not connected to a server")
	}

	for name := range seen {
		if name == selfName {
			return invalidField("invalid-restriction", "optionalClientRestriction",
				"cannot restrict a notification to the service owner itself")
		}
	}

	err := cl.SendServiceNotification(ctx, protocol.ServiceNotificationRequest{
		Service:                   service,
		Message:                   req.Message,
		OptionalClientRestriction: req.OptionalClientRestriction,
	})

	if err == nil {
		return nil
	}

	if errors.Is(err, client.ErrServiceNotificationUnsupported) {
		return httpapi.Unavailable("notifications-unsupported", "the connected server does not support service notifications")
	}

	if errors.Is(err, client.ErrServiceNotificationTimeout) {
		return httpapi.Unavailable("notification-timeout", "the server did not acknowledge the notification in time")
	}

	var rejected *client.ServiceNotificationRejectedError

	if errors.As(err, &rejected) {
		code := rejected.Code
		if code == "" {
			code = "notification-rejected"
		}

		field := ""

		switch code {
		case protocol.NotificationErrInvalidService, protocol.NotificationErrServiceNotFound:
			field = "service"
		case protocol.NotificationErrInvalidMessage:
			field = "message"
		case protocol.NotificationErrInvalidRestriction:
			field = "optionalClientRestriction"
		}

		if field != "" {
			return invalidField(code, field, rejected.Detail)
		}

		return httpapi.Unprocessable(code, rejected.Detail)
	}

	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}

	return err
}
