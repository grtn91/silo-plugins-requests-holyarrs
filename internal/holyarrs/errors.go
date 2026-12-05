package holyarrs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/httpclient"
)

// ErrNotFound is returned by FindAsk when no ask matches. It is a plugin-local
// sentinel, not an HTTP status.
var ErrNotFound = errors.New("holyarrs: no matching request")

// ErrNotAuthenticated is returned by GetMe when HolyArrs answers 2xx without
// an authenticated API-key identity (a login page, a proxy, an anonymous or
// local-network session).
var ErrNotAuthenticated = errors.New("HolyArrs did not authenticate the API key")

// ErrorBody is HolyArrs' JSON error envelope. Most routes send only Error;
// the "already in the library" conflict adds TitleID, Ready and Server.
type ErrorBody struct {
	Error   string `json:"error"`
	TitleID int64  `json:"title_id"`
	Ready   bool   `json:"ready"`
	// Server names a media server that already holds the title.
	Server string `json:"server"`
	// InLibrary is set when the body carried a title_id or a server, which
	// only the in-library conflict sends.
	InLibrary bool `json:"-"`
}

// ParseError returns the HTTP status and parsed HolyArrs error body of err, or
// ok=false when err is not an HTTP status error. A body that is not HolyArrs
// JSON (a proxy page) yields an empty ErrorBody.
func ParseError(err error) (code int, body ErrorBody, ok bool) {
	se, isStatus := errors.AsType[*httpclient.StatusError](err)
	if !isStatus {
		return 0, ErrorBody{}, false
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal([]byte(se.Body), &raw) == nil {
		_ = json.Unmarshal([]byte(se.Body), &body)
		_, hasTitle := raw["title_id"]
		_, hasServer := raw["server"]
		body.InLibrary = hasTitle || hasServer
	}
	return se.StatusCode, body, true
}

// StatusCode returns err's HTTP status, or 0 when it has none.
func StatusCode(err error) int {
	code, _, _ := ParseError(err)
	return code
}

// IsAmbiguous reports whether err leaves it unknown if HolyArrs acted on a
// write: the connection broke or timed out, HolyArrs failed with a 5xx, or a
// 2xx answer could not be read. The caller must reconcile before retrying.
func IsAmbiguous(err error) bool {
	if err == nil {
		return false
	}
	if code, _, ok := ParseError(err); ok {
		return code >= http.StatusInternalServerError
	}
	return true
}

// maxMessageRunes bounds messages taken from upstream error bodies.
const maxMessageRunes = 300

// Describe turns err into one short line for admins. It never contains the
// raw body of a non-HolyArrs page (a proxy's HTML), request headers or the
// API key.
func Describe(err error) string {
	if err == nil {
		return ""
	}
	if code, body, ok := ParseError(err); ok {
		if msg := clean(body.Error); msg != "" {
			return fmt.Sprintf("HolyArrs: %s (HTTP %d)", msg, code)
		}
		switch {
		case code == http.StatusUnauthorized:
			return "HolyArrs rejected the API key (HTTP 401)"
		case code == http.StatusForbidden:
			return "the HolyArrs account behind the API key may not do this (HTTP 403)"
		case code == http.StatusNotFound:
			return "HolyArrs answered 404 Not Found; check the base URL (HTTP 404)"
		case code == http.StatusTooManyRequests:
			return "HolyArrs is rate limiting requests; try again later (HTTP 429)"
		case code >= http.StatusInternalServerError:
			return fmt.Sprintf("HolyArrs or a proxy in front of it failed (HTTP %d)", code)
		}
		return fmt.Sprintf("HolyArrs answered HTTP %d", code)
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "HolyArrs did not answer in time"
	case errors.Is(err, context.Canceled):
		return "the call to HolyArrs was cancelled"
	case errors.Is(err, ErrNotAuthenticated), errors.Is(err, ErrNotFound):
		return err.Error()
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "decode response"):
		return "HolyArrs sent a response that is not the expected JSON; check the base URL"
	case strings.Contains(msg, "response too large"):
		return "HolyArrs sent a response that is too large"
	case strings.Contains(msg, "base url is required"):
		return "the connection has no base URL"
	case strings.Contains(msg, "api key is required"):
		return "the connection has no API key"
	case strings.Contains(msg, "request failed"):
		return "could not reach HolyArrs; check the base URL and that HolyArrs is running"
	}
	return "the call to HolyArrs failed"
}

// clean makes an upstream message one bounded line.
func clean(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > maxMessageRunes {
		r := []rune(s)
		s = string(r[:maxMessageRunes]) + "…"
	}
	return s
}
