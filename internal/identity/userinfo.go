package identity

import (
	"errors"
	"net/url"
	"strings"
)

// CheckUserinfo validates the authority before a declaration is canonicalized
// or sent to Git. Non-SSH schemes have no connection-label field. In particular,
// a token in the HTTPS username slot is indistinguishable from an account name.
func CheckUserinfo(raw string) error {
	v := strings.TrimSpace(raw)
	if !strings.Contains(v, "@") {
		return nil
	}
	if scheme, _, ok := strings.Cut(v, "://"); ok {
		u, err := url.Parse(v)
		if err != nil {
			return errors.New("malformed network source")
		}
		if u.User == nil {
			return nil
		}
		if _, password := u.User.Password(); password {
			return errors.New("network source must not contain a password")
		}
		if !strings.EqualFold(scheme, "ssh") {
			return errors.New("network source does not allow userinfo on this transport")
		}
		return nil
	}
	if user, _, ok := SCPUserHost(v); ok && strings.Contains(user, ":") {
		return errors.New("network source must not contain a password")
	}
	return nil
}

// DisplaySource returns a diagnostic spelling, never a transport input.
// If the authority cannot be separated from a malformed URL, omit the URL.
func DisplaySource(raw string) string {
	if !strings.Contains(raw, "@") {
		return raw
	}
	v := strings.TrimSpace(raw)
	if strings.Contains(v, "://") || strings.HasPrefix(v, "//") {
		u, err := url.Parse(v)
		if err != nil || u.Host == "" || u.Opaque != "" {
			return "<invalid Git source>"
		}
		// A rejected query or fragment may itself embed an account-bearing URL.
		u.User = nil
		u.RawQuery, u.Fragment, u.RawFragment, u.ForceQuery = "", "", "", false
		return u.String()
	}
	if _, host, ok := SCPUserHost(v); ok {
		at := strings.Index(v, "@")
		if at >= 0 && strings.HasPrefix(v[at+1:], host+":") {
			return v[at+1:]
		}
	}
	if strings.Contains(v, ":") && !IsDrivePath(v) && !strings.HasPrefix(v, "/") {
		return "<invalid Git source>"
	}
	return raw
}
