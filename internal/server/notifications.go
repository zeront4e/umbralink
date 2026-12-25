package server

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zeront4e/umbralink/internal/config"
	"github.com/zeront4e/umbralink/internal/notify"
	"github.com/zeront4e/umbralink/internal/protocol"
)

const (
	maxNotificationRequestIDBytes = 128
	// maxNotificationRestriction bounds the optional recipient list so a
	// client cannot force a large map allocation on every control message.
	maxNotificationRestriction = 256
)

func validNotificationRequestID(id string) bool {
	if id == "" || len(id) > maxNotificationRequestIDBytes {
		return false
	}

	for i := 0; i < len(id); i++ {
		c := id[i]
		if c < 0x21 || c > 0x7e {
			return false
		}
	}

	return true
}

func findServiceByName(services []protocol.Service, name string) (protocol.Service, bool) {
	for _, svc := range services {
		if svc.Name == name {
			return svc, true
		}
	}

	return protocol.Service{}, false
}

// handleServiceNotification validates a client's service notification
// request, sends a result to the requester and fans out the notification to
// every connected client that has access to the service (optionally narrowed
// by OptionalClientRestriction) and advertised notification support.
//
// The authenticated session name is the service owner: a client can only
// broadcast notifications for services it provides itself.
func (s *Server) handleServiceNotification(sess *session, req protocol.ServiceNotificationRequest) {
	result := protocol.ServiceNotificationResult{RequestID: req.RequestID}

	reject := func(code, detail string) {
		result.OK = false
		result.ErrorCode = code
		result.Error = detail
		_ = sess.sendJSON(protocol.TypeServiceNotifyResult, &result)
	}

	if !validNotificationRequestID(req.RequestID) {
		reject(protocol.NotificationErrInvalidRequest, "invalid request id")
		return
	}

	if !sess.allowNotify(time.Now()) {
		reject(protocol.NotificationErrRateLimited, "too many notifications; try again later")
		return
	}

	if len(req.OptionalClientRestriction) > maxNotificationRestriction {
		reject(protocol.NotificationErrInvalidRestriction, "too many restricted clients")
		return
	}

	if err := config.ValidateName(req.Service); err != nil {
		reject(protocol.NotificationErrInvalidService, "invalid service name")
		return
	}

	if strings.TrimSpace(req.Message) == "" {
		reject(protocol.NotificationErrInvalidMessage, "message is required")
		return
	}

	if utf8.RuneCountInString(req.Message) > notify.MaxMessageRunes {
		reject(protocol.NotificationErrInvalidMessage,
			fmt.Sprintf("message too long (max %d characters)", notify.MaxMessageRunes))
		return
	}

	restriction := make(map[string]bool, len(req.OptionalClientRestriction))

	for _, name := range req.OptionalClientRestriction {
		if err := config.ValidateName(name); err != nil {
			reject(protocol.NotificationErrInvalidRestriction, "invalid client name in restriction")
			return
		}

		if name == sess.name {
			reject(protocol.NotificationErrInvalidRestriction, "cannot restrict a notification to the service owner itself")
			return
		}

		if restriction[name] {
			reject(protocol.NotificationErrInvalidRestriction, "duplicate client name in restriction")
			return
		}

		restriction[name] = true
	}

	var (
		note          protocol.ServiceNotification
		recipients    []*session
		rejectionCode string
		rejectionText string
	)

	s.state.mu.RLock()

	cfg := s.state.cfg

	services := servicesFor(sess.name, cfg, s.state.announced[sess.name])

	svc, found := findServiceByName(services, req.Service)

	if !found {
		rejectionCode = protocol.NotificationErrServiceNotFound
		rejectionText = "the requesting client does not provide this service"
	} else {
		access := accessForLocked(cfg, sess.name, svc.Name)

		for name := range restriction {
			if cfg.ClientByName(name) == nil {
				rejectionCode = protocol.NotificationErrInvalidRestriction
				rejectionText = fmt.Sprintf("unknown client %q in restriction", name)
				break
			}

			if !access.Allows(name) {
				rejectionCode = protocol.NotificationErrInvalidRestriction
				rejectionText = fmt.Sprintf("client %q does not have access to service %q", name, svc.Name)
				break
			}
		}

		if rejectionCode == "" {
			sound := ""
			notificationURL := ""

			for _, sc := range cfg.ServicesForOwner(sess.name) {
				if sc.Name == svc.Name {
					sound = sc.Sound
					notificationURL = sc.NotificationURL
					break
				}
			}

			for name, target := range s.state.live {
				if target == nil || target == sess || name == sess.name {
					continue
				}

				if !access.Allows(name) {
					continue
				}

				if len(restriction) > 0 && !restriction[name] {
					continue
				}

				if !target.serviceNotifications {
					continue
				}

				recipients = append(recipients, target)
			}

			note = protocol.ServiceNotification{
				Owner:           sess.name,
				Service:         svc.Name,
				Message:         req.Message,
				Icon:            svc.Icon,
				Sound:           sound,
				NotificationURL: notificationURL,
			}
		}
	}

	s.state.mu.RUnlock()

	if rejectionCode != "" {
		reject(rejectionCode, rejectionText)
		return
	}

	data, err := protocol.EncodeJSON(&note)

	if err != nil || len(data) > protocol.MaxPayload {
		reject(protocol.NotificationErrTooLarge, "notification payload exceeds the protocol limit")
		return
	}

	result.OK = true

	if err := sess.sendJSON(protocol.TypeServiceNotifyResult, &result); err != nil {
		return
	}

	for _, target := range recipients {
		if err := target.send(protocol.TypeServiceNotification, data); err != nil {
			sess.log.Printf("service notification fanout to %s failed: %v",
				sanitizeLog(target.name, 64), err)
		}
	}

	sess.log.Printf("service notification from %s for service %q sent to %d client(s)",
		sanitizeLog(sess.name, 64), sanitizeLog(note.Service, 64), len(recipients))
}
