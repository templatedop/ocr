package client

import "strings"

const apiVersionSuffix = "/v1"

// StripAPIVersion trims whitespace, trailing slashes and one trailing "/v1".
// Use it for services whose code appends "/v1/..." itself, so the configured
// base URL works whether or not the deployed value already ends in /v1.
func StripAPIVersion(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	return strings.TrimSuffix(base, apiVersionSuffix)
}

// EnsureAPIVersion trims whitespace and trailing slashes and appends "/v1" when
// it is missing. Use it for services whose code appends only the resource path
// (e.g. "/office"). An empty base stays empty.
func EnsureAPIVersion(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" || strings.HasSuffix(base, apiVersionSuffix) {
		return base
	}
	return base + apiVersionSuffix
}
