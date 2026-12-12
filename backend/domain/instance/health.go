// Package instance defines the health states exposed by the legacy API.
package instance

type Health string

const (
	OK          Health = "ok"
	Unavailable Health = "unavailable"
)
