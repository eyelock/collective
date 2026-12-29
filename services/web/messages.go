package main

import (
	"encoding/base64"
	"net/http"
	"strings"
)

// A page message is named in the address by a short code, never carried there as
// text. Text that is only known at run time, such as the reason an upstream
// service gave, travels in a one-shot cookie under the code "detail".
const (
	messageCookie  = "col_message"
	detailCode     = "detail"
	messageMaxRune = 1000
)

const bindingTakenMessage = "That reference is already bound."

var pageMessages = map[string]string{
	// Saved, done, sent.
	"saved":                 "Saved.",
	"save_failed":           "Couldn't save that.",
	"preferences_saved":     "Preferences saved.",
	"details_saved":         "Details saved.",
	"skill_mode_saved":      "Default skill mode saved.",
	"model_saved":           "Your default model was saved.",
	"test_queued":           "Test notification queued",
	"export_requested":      "Data export requested. You'll be notified when it's ready to download.",
	"deletion_requested":    "Deletion request submitted. Your interaction history will be erased within minutes.",
	"nomination_filed":      "Nomination filed.",
	"card_added":            "Card added.",
	"card_updated":          "Card updated.",
	"card_removed":          "Card removed.",
	"store_created":         "Store created",
	"store_renamed":         "Renamed",
	"store_deleted":         "Store deleted",
	"link_added":            "Link added",
	"identity_linked":       "Handle linked. Prove it so that it counts.",
	"identity_removed":      "Handle removed.",
	"identity_code_sent":    "Code sent. Enter it below.",
	"identity_line_ready":   "Post the line below to prove the handle.",
	"identity_proven":       "Handle proven.",
	"file_uploaded":         "File uploaded",
	"item_deleted":          "Item deleted",
	"requested":             "Booking requested.",
	"confirmed":             "Booking confirmed.",
	"declined":              "Booking declined.",
	"cancelled":             "Booking cancelled.",
	"messaged":              "Message sent.",
	"unreachable":           "Couldn't reach the collective.",
	"collective_unreach":    "couldn't reach the collective",
	"gateway_unreachable":   "Couldn't reach the gateway.",
	"model_not_selectable":  "That model isn't selectable.",
	"key_missing":           "Pick a vendor and enter a key.",
	"key_save_failed":       "Couldn't save the key.",
	"bad_form":              "bad form",
	"pick_agent":            "pick an agent first",
	"designation_kept":      "couldn't remove the designation",
	"binding_taken":         bindingTakenMessage,
	"cancel_reason_missing": "say a word about why you're cancelling — the other party will see it",
	"cancel_unreachable":    "couldn't reach the collective — the booking wasn't cancelled",
}

var messageCodes = func() map[string]string {
	m := make(map[string]string, len(pageMessages))
	for code, text := range pageMessages {
		m[text] = code
	}
	return m
}()

// messageURL returns dest with param naming text's code, ready to redirect to.
func (s *server) messageURL(w http.ResponseWriter, r *http.Request, dest, param, text string) string {
	code, ok := messageCodes[text]
	if !ok {
		code = detailCode
		if rs := []rune(text); len(rs) > messageMaxRune {
			text = string(rs[:messageMaxRune]) + "…"
		}
		s.setCookie(w, r, messageCookie, base64.RawURLEncoding.EncodeToString([]byte(text)), 60)
	}
	dest, fragment, hasFragment := strings.Cut(dest, "#")
	sep := "?"
	if strings.Contains(dest, "?") {
		sep = "&"
	}
	dest += sep + param + "=" + code
	if hasFragment {
		dest += "#" + fragment
	}
	return dest
}

// pageMessage is the message the request's param names, or "" for anything that
// is not a known code.
func (s *server) pageMessage(w http.ResponseWriter, r *http.Request, param string) string {
	code := r.URL.Query().Get(param)
	if code != detailCode {
		return pageMessages[code]
	}
	c, err := r.Cookie(messageCookie)
	if err != nil {
		return ""
	}
	s.clearCookie(w, r, messageCookie)
	text, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return ""
	}
	return string(text)
}
