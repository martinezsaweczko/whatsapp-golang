package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow/types"
)

type fakeNotificationSender struct {
	calls []struct {
		To   types.JID
		Text string
	}
	err error
}

func (f *fakeNotificationSender) SendText(_ context.Context, to types.JID, text string) error {
	f.calls = append(f.calls, struct {
		To   types.JID
		Text string
	}{To: to, Text: text})
	return f.err
}

func newNotificationHandler(t *testing.T, sender *fakeNotificationSender) *NotificationHandler {
	t.Helper()
	h, err := (NotificationHandlerConfig{
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Sender: sender,
	}).NewNotificationHandler()
	if err != nil {
		t.Fatalf("failed to create handler: %v", err)
	}
	return h
}

func TestNotificationHandlerSend(t *testing.T) {
	sender := &fakeNotificationSender{}
	h := newNotificationHandler(t, sender)

	body := `{"recipient":"15551234567","message":"hello"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.send(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusAccepted)
	}
	if len(sender.calls) != 1 {
		t.Fatalf("sent %d messages, want 1", len(sender.calls))
	}
	wantJID := types.NewJID("15551234567", types.DefaultUserServer)
	if sender.calls[0].To != wantJID {
		t.Errorf("recipient JID = %v, want %v", sender.calls[0].To, wantJID)
	}
	if sender.calls[0].Text != "hello" {
		t.Errorf("message = %q, want %q", sender.calls[0].Text, "hello")
	}
}

func TestNotificationHandlerFullJID(t *testing.T) {
	sender := &fakeNotificationSender{}
	h := newNotificationHandler(t, sender)

	body := `{"recipient":"120363420531996267@g.us","message":"group hello"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.send(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusAccepted)
	}
	if len(sender.calls) != 1 {
		t.Fatalf("sent %d messages, want 1", len(sender.calls))
	}
	wantJID := types.NewJID("120363420531996267", types.GroupServer)
	if sender.calls[0].To != wantJID {
		t.Errorf("recipient JID = %v, want %v", sender.calls[0].To, wantJID)
	}
}

func TestNotificationHandlerValidation(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"invalid JSON", `{`},
		{"missing message", `{"recipient":"15551234567"}`},
		{"missing recipient", `{"message":"hello"}`},
		{"empty fields", `{"recipient":"","message":""}`},
		{"unknown field", `{"recipient":"15551234567","message":"hello","extra":"x"}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sender := &fakeNotificationSender{}
			h := newNotificationHandler(t, sender)

			req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			h.send(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want %d", rec.Code, http.StatusBadRequest)
			}
			if len(sender.calls) != 0 {
				t.Error("sender should not have been called")
			}
		})
	}
}

func TestNotificationHandlerSendError(t *testing.T) {
	sender := &fakeNotificationSender{err: errors.New("send failed")}
	h := newNotificationHandler(t, sender)

	body := `{"recipient":"15551234567","message":"hello"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.send(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadGateway)
	}
}

func TestNotificationHandlerInvalidJID(t *testing.T) {
	sender := &fakeNotificationSender{}
	h := newNotificationHandler(t, sender)

	body := `{"recipient":"not-a-jid","message":"hello"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.send(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

// failingSender fails only for the listed JIDs
type failingSender struct {
	fakeNotificationSender
	fail map[string]bool
}

func (f *failingSender) SendText(ctx context.Context, to types.JID, text string) error {
	_ = f.fakeNotificationSender.SendText(ctx, to, text)
	if f.fail[to.String()] {
		return errors.New("send failed")
	}
	return nil
}

func postNotification(t *testing.T, sender NotificationSender, body string) (*httptest.ResponseRecorder, notificationResponse) {
	t.Helper()
	h, err := (NotificationHandlerConfig{
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Sender: sender,
	}).NewNotificationHandler()
	if err != nil {
		t.Fatalf("failed to create handler: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.send(rec, req)
	var resp notificationResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return rec, resp
}

func TestNotificationHandlerMultipleRecipients(t *testing.T) {
	tests := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "recipients array",
			body: `{"recipients":["15551234567","120363420531996267@g.us"],"message":"hello"}`,
			want: []string{"15551234567@s.whatsapp.net", "120363420531996267@g.us"},
		},
		{
			name: "recipient and recipients merged, single first",
			body: `{"recipient":"15550000000","recipients":["15551234567"],"message":"hello"}`,
			want: []string{"15550000000@s.whatsapp.net", "15551234567@s.whatsapp.net"},
		},
		{
			name: "duplicates across formats sent once",
			body: `{"recipient":"+15551234567","recipients":["15551234567@c.us"," 15551234567@s.whatsapp.net ","15551234567"],"message":"hello"}`,
			want: []string{"15551234567@s.whatsapp.net"},
		},
		{
			name: "blank entries ignored",
			body: `{"recipient":"","recipients":["", "15551234567"],"message":"hello"}`,
			want: []string{"15551234567@s.whatsapp.net"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sender := &fakeNotificationSender{}
			rec, resp := postNotification(t, sender, tc.body)

			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusAccepted, rec.Body.String())
			}
			if resp.Status != "sent" || len(resp.Results) != len(tc.want) {
				t.Fatalf("response = %+v", resp)
			}
			if len(sender.calls) != len(tc.want) {
				t.Fatalf("sent %d messages, want %d", len(sender.calls), len(tc.want))
			}
			for i, jid := range tc.want {
				if sender.calls[i].To.String() != jid || sender.calls[i].Text != "hello" {
					t.Errorf("call %d = %+v, want %s", i, sender.calls[i], jid)
				}
				if resp.Results[i] != (notificationResult{Recipient: jid, Status: "sent"}) {
					t.Errorf("result %d = %+v", i, resp.Results[i])
				}
			}
		})
	}
}

func TestNotificationHandlerMultipleRecipientsValidation(t *testing.T) {
	tooMany := make([]string, maxNotificationRecipients+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf(`"155500%05d"`, i)
	}
	atLimit := strings.Join(tooMany[:maxNotificationRecipients], ",")

	tests := []struct {
		name string
		body string
		code int
	}{
		{"empty array", `{"recipients":[],"message":"hello"}`, http.StatusBadRequest},
		{"only blanks", `{"recipients":["", " "],"message":"hello"}`, http.StatusBadRequest},
		{"one invalid sends nothing", `{"recipients":["15551234567","not-a-jid"],"message":"hello"}`, http.StatusBadRequest},
		{"invalid single with valid array", `{"recipient":"bad","recipients":["15551234567"],"message":"hello"}`, http.StatusBadRequest},
		{"over the cap", `{"recipients":[` + strings.Join(tooMany, ",") + `],"message":"hello"}`, http.StatusBadRequest},
		{"recipients not an array", `{"recipients":"15551234567","message":"hello"}`, http.StatusBadRequest},
		{"at the cap", `{"recipients":[` + atLimit + `],"message":"hello"}`, http.StatusAccepted},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sender := &fakeNotificationSender{}
			rec, _ := postNotification(t, sender, tc.body)
			if rec.Code != tc.code {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.code, rec.Body.String())
			}
			if tc.code == http.StatusBadRequest && len(sender.calls) != 0 {
				t.Errorf("sender called %d times on a rejected request", len(sender.calls))
			}
		})
	}
}

func TestNotificationHandlerPartialFailure(t *testing.T) {
	sender := &failingSender{fail: map[string]bool{"15550000000@s.whatsapp.net": true}}
	rec, resp := postNotification(t, sender, `{"recipients":["15550000000","15551234567"],"message":"hello"}`)

	if rec.Code != http.StatusMultiStatus {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusMultiStatus)
	}
	want := []notificationResult{
		{Recipient: "15550000000@s.whatsapp.net", Status: "failed", Error: "failed to send notification"},
		{Recipient: "15551234567@s.whatsapp.net", Status: "sent"},
	}
	if resp.Status != "partial" || len(resp.Results) != 2 || resp.Results[0] != want[0] || resp.Results[1] != want[1] {
		t.Errorf("response = %+v, want partial %+v", resp, want)
	}
	if len(sender.calls) != 2 {
		t.Errorf("a failure must not stop the remaining sends: %d calls", len(sender.calls))
	}
}

func TestNotificationHandlerAllFailed(t *testing.T) {
	sender := &fakeNotificationSender{err: errors.New("send failed")}
	rec, _ := postNotification(t, sender, `{"recipients":["15550000000","15551234567"],"message":"hello"}`)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadGateway)
	}
	var body struct {
		Error   string               `json:"error"`
		Results []notificationResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error != "failed to send notification" || len(body.Results) != 2 {
		t.Errorf("body = %+v", body)
	}
}
