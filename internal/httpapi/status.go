package httpapi

import (
	"context"
	"time"
)

// StatusProvider supplies a point-in-time snapshot for get-status. It must be
// safe for concurrent use and must not mutate tunnel state or count as tunnel
// activity.
type StatusProvider func(ctx context.Context) (GetStatusResponse, error)

// RegisterStatusAction registers get-status on reg. Both hosts use the same
// action and response contract; the provider decides which role-specific
// section (Client or Server) is populated.
func RegisterStatusAction(reg *Registry, provider StatusProvider) {
	Register(reg, ActionSpec[NoRequest, GetStatusResponse]{
		Name:    "get-status",
		Summary: "Get a snapshot of this umbralink instance and its reachable peers.",
		Notes: "Returns the instance role and version, plus role-specific data: a client lists its saved servers, " +
			"current connection and reachable peers with their services; a server lists its configured clients, " +
			"connected clients and its own services. Obtain an access token from the instance UI " +
			"(client Settings or the server web UI) and send it as Authorization: Bearer <token>. " +
			"Read-only: calling this action does not count as tunnel activity.",
		SuccessStatus: 200,
		Handle: func(ctx context.Context, _ *NoRequest) (*GetStatusResponse, error) {
			resp, err := provider(ctx)

			if err != nil {
				return nil, err
			}

			if resp.GeneratedAt.IsZero() {
				resp.GeneratedAt = time.Now().UTC()
			}

			return &resp, nil
		},
	})
}

// ServiceFromProtocol builds the shared API service type from primitive
// values. Hosts use it to avoid each adapter inventing a slightly different
// service representation.
func ServiceFromProtocol(name, description string, httpWeb bool, ports []ServicePort, reachability Reachability) Service {
	if ports == nil {
		ports = []ServicePort{}
	}

	return Service{
		Name:         name,
		Description:  description,
		HTTP:         httpWeb,
		Ports:        ports,
		Reachability: reachability,
	}
}
