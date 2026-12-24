//go:build !nogui

package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/zeront4e/umbralink/internal/httpapi"
)

func TestSendServiceNotificationActionRegistration(t *testing.T) {
	reg := httpapi.NewRegistry()

	a := &App{}
	a.registerSendServiceNotificationAction(reg)

	var info *httpapi.ActionInfo

	for _, action := range reg.Actions() {
		if action.Name == "send-service-notification" {
			action := action
			info = &action
		}
	}

	if info == nil {
		t.Fatal("send-service-notification action not registered")
	}

	if info.SuccessStatus != 204 || info.Path != "/api/v1/actions/send-service-notification" {
		t.Fatalf("unexpected action metadata: %+v", info)
	}

	if strings.TrimSpace(info.Summary) == "" || info.Notes == "" {
		t.Fatalf("action documentation missing: %+v", info)
	}
}

func TestSendServiceNotificationValidationAndNotConnected(t *testing.T) {
	a := &App{}
	ctx := context.Background()

	cases := []struct {
		name string
		req  httpapi.SendServiceNotificationRequest
		code string
	}{
		{"bad service", httpapi.SendServiceNotificationRequest{Service: "Bad Name", Message: "m"}, "invalid-service"},
		{"empty message", httpapi.SendServiceNotificationRequest{Service: "svc", Message: "  "}, "invalid-message"},
		{"long message", httpapi.SendServiceNotificationRequest{Service: "svc", Message: strings.Repeat("x", 2001)}, "invalid-message"},
		{"bad restriction", httpapi.SendServiceNotificationRequest{Service: "svc", Message: "m", OptionalClientRestriction: []string{"Bad Name"}}, "invalid-restriction"},
		{"duplicate restriction", httpapi.SendServiceNotificationRequest{Service: "svc", Message: "m", OptionalClientRestriction: []string{"bob", "bob"}}, "invalid-restriction"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := a.sendServiceNotification(ctx, &tc.req)

			pe, ok := err.(*httpapi.ProblemError)

			if !ok {
				t.Fatalf("err = %T %v, want *httpapi.ProblemError", err, err)
			}

			if pe.Status != 422 || pe.Code != tc.code {
				t.Fatalf("problem = %d %q, want 422 %q", pe.Status, pe.Code, tc.code)
			}
		})
	}

	// Valid input but the app is not connected.
	err := a.sendServiceNotification(ctx, &httpapi.SendServiceNotificationRequest{
		Service: "svc",
		Message: "hello",
	})

	pe, ok := err.(*httpapi.ProblemError)

	if !ok || pe.Status != 503 || pe.Code != "not-connected" {
		t.Fatalf("not connected: err=%v, want 503 not-connected", err)
	}
}
