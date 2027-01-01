// Package wire describes the subset of the Pepper protocol used by Parcel.
package wire

import "encoding/json"

type Account struct {
	Sender string `json:"senderId"`
	Target string `json:"target"`
	Owner  bool   `json:"owner"`
}
type Frame struct {
	Active      *bool             `json:"active,omitempty"`
	Accounts    []Account         `json:"accounts,omitempty"`
	Type        string            `json:"type"`
	Bot         string            `json:"botId,omitempty"`
	Token       string            `json:"token,omitempty"`
	Caps        []string          `json:"capabilities,omitempty"`
	Code        string            `json:"code,omitempty"`
	Event       string            `json:"eventId,omitempty"`
	Request     string            `json:"requestId,omitempty"`
	Sender      string            `json:"senderId,omitempty"`
	Chat        string            `json:"chatId,omitempty"`
	Message     string            `json:"messageId,omitempty"`
	Destination string            `json:"destinationId,omitempty"`
	Kind        string            `json:"kind,omitempty"`
	Owner       bool              `json:"owner,omitempty"`
	Text        string            `json:"text,omitempty"`
	View        json.RawMessage   `json:"view,omitempty"`
	Target      string            `json:"target,omitempty"`
	Notify      *bool             `json:"notify,omitempty"`
	ViewID      string            `json:"viewId,omitempty"`
	Surface     string            `json:"surface,omitempty"`
	Revision    int64             `json:"revision,omitempty"`
	SeenCursor  int64             `json:"seenCursor,omitempty"`
	Action      string            `json:"actionId,omitempty"`
	Fields      map[string]string `json:"fields,omitempty"`
}
