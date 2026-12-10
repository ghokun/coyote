package api

import "encoding/json"

// Criteria selects messages. Every condition that is set must hold.
type Criteria struct {
	// Exchange the message was published to (exact name, required).
	Exchange string `json:"exchange"`
	// RoutingKey is a topic pattern: * is one word, # is zero or more.
	// Empty matches any key.
	RoutingKey string `json:"routingKey,omitempty"`
	// Headers must all be present with these values.
	Headers map[string]string `json:"headers,omitempty"`
	Body    *BodyCriteria     `json:"body,omitempty"`
}

// BodyCriteria conditions the message body.
type BodyCriteria struct {
	// Contains is a literal, case-sensitive substring.
	Contains string `json:"contains,omitempty"`
	// JSON must be contained in the body: objects may have extra fields,
	// arrays and scalars must be equal.
	JSON json.RawMessage `json:"json,omitempty"`
}
