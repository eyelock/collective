package main

import (
	"fmt"
	"strings"
)

const maxMessageLen = 8000

// validateMessageBody trims + bounds a message (FR78). Empty is rejected.
func validateMessageBody(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", fmt.Errorf("message body required")
	}
	if len(body) > maxMessageLen {
		return "", fmt.Errorf("message too long (%d > %d)", len(body), maxMessageLen)
	}
	return body, nil
}

// isEdgeParticipant reports whether caller is one of the two parties on the
// edge — the only people allowed to read/post on that thread (FR78), mirroring
// the review-thread participant rule.
func isEdgeParticipant(edge networkEdge, caller string) bool {
	return caller == edge.IntroducerID || caller == edge.MemberID
}
