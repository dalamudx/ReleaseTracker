// Package discovery holds the inputs for a single configured source, before channel selection.
package discovery

import "time"

type Credential struct {
	Token, Username, Password string `json:"-"`
}

type Source struct {
	Kind, Repo, Mode, Registry, Image, CredentialName string
	Credential                                        *Credential `json:"-"`
	Limit                                             int
	Timeout                                           time.Duration
	FallbackTags, AllowRedirects                      bool
}
