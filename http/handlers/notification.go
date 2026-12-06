package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode"

	"github.com/martinezsaweczko/whatsappBot-golang/http/middleware"
	"go.mau.fi/whatsmeow/types"
)

// NotificationSender sends a plain text message to a WhatsApp JID.
type NotificationSender interface {
	SendText(ctx context.Context, to types.JID, text string) error
}

// NotificationHandlerConfig holds dependencies for the notification handler.
type NotificationHandlerConfig struct {
	Log      *slog.Logger
	Sender   NotificationSender
	BasePath string
}

// NotificationHandler exposes an HTTP endpoint for sending WhatsApp text messages.
type NotificationHandler struct {
	log      *slog.Logger
	sender   NotificationSender
	basePath string
}

// maxNotificationRecipients caps the distinct recipients of one request.
const maxNotificationRecipients = 50

// notificationRequest is the body of POST {basePath}/notifications. At least
// one of Recipient and Recipients is required; both may be combined.
type notificationRequest struct {
	Recipient  string   `json:"recipient,omitempty" example:"34645568517"`
	Recipients []string `json:"recipients,omitempty" example:"34645568517,120363420531996267@g.us"`
	Message    string   `json:"message"`
}

// notificationResult is the outcome of the send to one recipient.
type notificationResult struct {
	Recipient string `json:"recipient"`       // Normalized JID
	Status    string `json:"status"`          // sent or failed
	Error     string `json:"error,omitempty"` // Set when failed
}

// notificationResponse is returned when at least one message was sent.
// Status is "sent" when all were sent and "partial" otherwise.
type notificationResponse struct {
	Status  string               `json:"status"`
	Results []notificationResult `json:"results"`
}

// notificationErrorResponse is returned when every send failed.
type notificationErrorResponse struct {
	Error   string               `json:"error"`
	Results []notificationResult `json:"results"`
}

// errorResponse is a generic JSON error body.
type errorResponse struct {
	Error string `json:"error"`
}

// NewNotificationHandler creates a new notification handler.
func (c NotificationHandlerConfig) NewNotificationHandler() (*NotificationHandler, error) {
	if c.Log == nil {
		return nil, fmt.Errorf("notification handler logger is required")
	}
	if c.Sender == nil {
		return nil, fmt.Errorf("notification sender is required")
	}
	return &NotificationHandler{
		log:      c.Log,
		sender:   c.Sender,
		basePath: c.BasePath,
	}, nil
}

// RegisterRoutes registers POST {basePath}/notifications.
func (h *NotificationHandler) RegisterRoutes(router Router, middlewares ...middleware.Middleware) {
	path := h.basePath + "/notifications"
	if len(middlewares) > 0 {
		router.HandleFuncWithMiddleware("POST "+path, h.send, middlewares...)
	} else {
		router.HandleFunc("POST "+path, h.send)
	}
}

// Send a WhatsApp text notification.
//
//	@Summary      Send a WhatsApp notification
//	@Description  Sends a plain text message to one or more WhatsApp recipients. Use "recipient" (single), "recipients" (array, up to 50) or both; duplicates are sent once. All recipients are validated before anything is sent. Returns 202 when every message was sent, 207 when some failed and 502 when all failed, with per-recipient results.
//	@Tags         Whatsapp
//	@Accept       json
//	@Produce      json
//	@Param        request body notificationRequest true "Notification"
//	@Success      202 {object} notificationResponse
//	@Success      207 {object} notificationResponse
//	@Failure      400 {object} errorResponse
//	@Failure      502 {object} notificationErrorResponse
//	@Router       /api/v1/notifications [post]
func (h *NotificationHandler) send(w http.ResponseWriter, r *http.Request) {
	var req notificationRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "invalid request body"})
		return
	}

	req.Message = strings.TrimSpace(req.Message)
	jids, err := resolveRecipients(append([]string{req.Recipient}, req.Recipients...))
	if err == nil && req.Message == "" {
		err = fmt.Errorf("recipient and message are required")
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: err.Error()})
		return
	}

	h.log.Info("Sending WhatsApp notification", "recipients", len(jids))

	results := make([]notificationResult, 0, len(jids))
	sent := 0
	for _, jid := range jids {
		result := notificationResult{Recipient: jid.String(), Status: "sent"}
		if err := h.sender.SendText(r.Context(), jid, req.Message); err != nil {
			h.log.Error("Failed to send WhatsApp notification", "jid", jid.String(), "error", err)
			result.Status = "failed"
			result.Error = "failed to send notification"
		} else {
			sent++
		}
		results = append(results, result)
	}

	switch {
	case sent == len(jids):
		writeJSON(w, http.StatusAccepted, notificationResponse{Status: "sent", Results: results})
	case sent > 0:
		writeJSON(w, http.StatusMultiStatus, notificationResponse{Status: "partial", Results: results})
	default:
		writeJSON(w, http.StatusBadGateway, notificationErrorResponse{Error: "failed to send notification", Results: results})
	}
}

// resolveRecipients parses every non-blank recipient, keeping the first
// occurrence of each JID in order. Any invalid recipient fails the whole list,
// as do an empty list and one over maxNotificationRecipients.
func resolveRecipients(recipients []string) ([]types.JID, error) {
	var jids []types.JID
	seen := map[types.JID]bool{}
	for _, recipient := range recipients {
		recipient = strings.TrimSpace(recipient)
		if recipient == "" {
			continue
		}
		jid, err := parseRecipient(recipient)
		if err != nil {
			return nil, fmt.Errorf("recipient %q: %w", recipient, err)
		}
		if seen[jid] {
			continue
		}
		seen[jid] = true
		jids = append(jids, jid)
	}
	if len(jids) == 0 {
		return nil, fmt.Errorf("recipient and message are required")
	}
	if len(jids) > maxNotificationRecipients {
		return nil, fmt.Errorf("at most %d recipients are allowed, got %d", maxNotificationRecipients, len(jids))
	}
	return jids, nil
}

// parseRecipient converts a recipient string into a WhatsApp JID.
// If the string contains an "@" it is parsed as a full JID; legacy @c.us user
// JIDs are normalized to @s.whatsapp.net. Otherwise the string is treated as an
// E.164 phone number and converted to user@s.whatsapp.net.
func parseRecipient(recipient string) (types.JID, error) {
	if strings.Contains(recipient, "@") {
		jid, err := types.ParseJID(recipient)
		if err != nil || jid.User == "" || jid.Server == "" {
			return types.EmptyJID, fmt.Errorf("invalid WhatsApp JID: %s", recipient)
		}
		if jid.Server == "c.us" {
			jid = types.NewJID(jid.User, types.DefaultUserServer)
		}
		return jid, nil
	}

	phone := strings.TrimPrefix(strings.TrimSpace(recipient), "+")
	if err := validatePhone(phone); err != nil {
		return types.EmptyJID, err
	}
	return types.NewJID(phone, types.DefaultUserServer), nil
}

func validatePhone(phone string) error {
	if len(phone) < 8 || len(phone) > 15 {
		return fmt.Errorf("phone number must contain 8 to 15 digits")
	}
	for _, char := range phone {
		if !unicode.IsDigit(char) {
			return fmt.Errorf("phone number must contain only digits with an optional leading +")
		}
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
