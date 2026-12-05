package router

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"

	"github.com/grtn91/silo-plugins-requests-holyarrs/internal/holyarrs"
)

// Config keys (manifest config_schema / admin_form).
const (
	keySupports4K   = "supports_4k"
	keyAutoApprove  = "auto_approve"
	keyHDQuality    = "hd_quality"
	keyFourKQuality = "fourk_quality"
)

// Connection is the per-call HolyArrs connection: base URL and API key (host
// chrome) plus the plugin_config fields. A Silo request route can override
// any plugin_config field per rule; the host sends the merged config.
type Connection struct {
	ID         string
	BaseURL    string
	APIKey     string
	Supports4K bool
	// AutoApprove approves the HolyArrs ask when HolyArrs left it waiting:
	// Silo has already approved the request.
	AutoApprove bool
	// HDQuality and FourKQuality are the HolyArrs quality line ids HD and
	// 4K targets are asked in.
	HDQuality    string
	FourKQuality string

	// fieldErrs holds config values that are present but malformed.
	fieldErrs map[string]string
}

// connectionFromRouter parses a host-supplied RouterConnection. Absent fields
// take the manifest defaults (auto_approve on, standard and 4k lines), so a
// connection saved before a field existed behaves as the form shows it.
func connectionFromRouter(c *pluginv1.RouterConnection) Connection {
	conn := Connection{
		ID:           c.GetId(),
		BaseURL:      strings.TrimSpace(c.GetBaseUrl()),
		APIKey:       c.GetApiKey(),
		AutoApprove:  true,
		HDQuality:    holyarrs.QualityStandard,
		FourKQuality: holyarrs.QualityFourK,
		fieldErrs:    map[string]string{},
	}
	cfg := c.GetConfig()
	if cfg == nil {
		return conn
	}
	m := cfg.AsMap()
	conn.Supports4K = boolField(m, keySupports4K, false, conn.fieldErrs)
	conn.AutoApprove = boolField(m, keyAutoApprove, true, conn.fieldErrs)
	conn.HDQuality = qualityField(m, keyHDQuality, holyarrs.QualityStandard, conn.fieldErrs)
	conn.FourKQuality = qualityField(m, keyFourKQuality, holyarrs.QualityFourK, conn.fieldErrs)
	return conn
}

// boolField reads a switch. The admin form stores booleans; "true"/"false"
// strings are accepted for configs written through the API.
func boolField(m map[string]any, key string, def bool, errs map[string]string) bool {
	switch v := m[key].(type) {
	case nil:
		return def
	case bool:
		return v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true":
			return true
		case "false":
			return false
		case "":
			return def
		}
	}
	errs[key] = fmt.Sprintf("%s must be true or false", key)
	return def
}

// qualityField reads a quality line id. Empty keeps the default.
func qualityField(m map[string]any, key, def string, errs map[string]string) string {
	switch v := m[key].(type) {
	case nil:
		return def
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return def
		}
		if !validQualityID(s) {
			errs[key] = fmt.Sprintf("%s: %q is not a HolyArrs quality id (standard, 4k or own-…)", key, s)
			return def
		}
		return s
	}
	errs[key] = fmt.Sprintf("%s must be a HolyArrs quality id", key)
	return def
}

// validQualityID accepts HolyArrs' line ids: the built-in standard and 4k,
// and own- with 1 to 20 lowercase letters or digits (requests.ownLine).
func validQualityID(id string) bool {
	if id == holyarrs.QualityStandard || id == holyarrs.QualityFourK {
		return true
	}
	rest, ok := strings.CutPrefix(id, holyarrs.OwnQualityPrefix)
	if !ok || rest == "" || len(rest) > 20 {
		return false
	}
	for _, c := range rest {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// QualityFor returns the HolyArrs line a Silo tier is asked in.
func (c Connection) QualityFor(is4k bool) string {
	if is4k {
		return c.FourKQuality
	}
	return c.HDQuality
}

// FieldErrors checks the config on its own, without HolyArrs: malformed
// values, and lines that cannot serve their tier. The 4K line must be a copy
// kept apart from the main one (4k or an owner line), and the HD line must not
// be the 4K line, or HD and 4K requests would land on the same copy.
func (c Connection) FieldErrors() map[string]string {
	out := map[string]string{}
	for k, v := range c.fieldErrs {
		out[k] = v
	}
	if _, bad := out[keyHDQuality]; !bad && c.HDQuality == holyarrs.QualityFourK {
		out[keyHDQuality] = "hd_quality cannot be the 4K line; pick the line HD requests are asked in"
	}
	if _, bad := out[keyFourKQuality]; !bad && c.Supports4K && c.FourKQuality == holyarrs.QualityStandard {
		out[keyFourKQuality] = "fourk_quality cannot be the standard line: 4K requests would be asked as the main HD copy"
	}
	if _, bad := out[keyFourKQuality]; !bad && c.Supports4K && c.FourKQuality == c.HDQuality {
		out[keyFourKQuality] = "fourk_quality must differ from hd_quality"
	}
	return out
}

// errBaseURL is the reason a base URL is unusable.
var errBaseURL = errors.New("base URL must be an http:// or https:// address without credentials, query or fragment")

// checkBaseURL validates the connection's base URL: http or https, a host,
// and no user info, query or fragment (credentials go in the API key field).
func checkBaseURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errBaseURL
	}
	return nil
}
