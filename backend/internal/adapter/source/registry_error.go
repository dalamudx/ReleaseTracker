// Package source translates provider responses to safe task diagnostics.
package source

import "strconv"

// RegistryTagListFailure classifies a failed list request. A registry's HTTP status is
// not the status of the signed-in user's task API. No request, URL or response body is retained.
func RegistryTagListFailure(status int) string {
	switch status {
	case 401:
		return "registry_authentication_failed"
	case 403:
		return "registry_access_denied"
	case 404:
		return "registry_repository_not_found"
	}
	if status >= 400 && status <= 599 {
		return "upstream_http_" + strconv.Itoa(status)
	}
	return "fetch_failed"
}
