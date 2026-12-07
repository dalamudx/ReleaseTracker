package runtimeprobe

import "regexp"

// Only the finite diagnosis leaves the adapter; registry messages may contain private URLs.
var (
	terminalPull     = regexp.MustCompile(`(?i)unauthorized|authentication required|forbidden|denied|manifest unknown|manifest_unknown|invalid reference|no basic auth credentials|insufficient_scope|name_unknown|\b(?:manifest|repository|image)\s+(?:not found|does not exist)\b|/manifests/[^\r\n]{0,512}\b404\b`)
	missingBlob      = regexp.MustCompile(`(?i)\b(?:blob unknown|unknown blob|blob_unknown)\b|(?:\b(?:blob|layer|content descriptor)\b|/blobs/)[^\r\n]{0,512}\b(?:not\s*found|404)\b`)
	missingReference = regexp.MustCompile(`(?i)\bfailed to resolve (?:reference|image)\b[^\r\n]{0,512}\bnot found\b`)
	transientPull    = regexp.MustCompile(`(?i)timed?\s*out|timeout|deadline exceeded|connection (?:reset|refused)|temporary failure|tls handshake timeout|unexpected eof|(?:status|code|response).*5\d\d|server gave http response`)
)

type podContainerState struct {
	Waiting    struct{ Reason, Message string }
	Terminated struct{ Reason string }
}

func (s podContainerState) diagnosis() string {
	switch s.Waiting.Reason {
	case "InvalidImageName", "ErrImageNeverPull":
		return "invalid_image"
	case "CreateContainerConfigError", "CreateContainerError", "RunContainerError", "CrashLoopBackOff":
		return "container_start_failed"
	case "ErrImagePull", "ImagePullBackOff":
		m := s.Waiting.Message
		switch {
		case terminalPull.MatchString(m):
			return "invalid_image"
		case missingBlob.MatchString(m):
			return "image_pull_retrying"
		case missingReference.MatchString(m):
			return "invalid_image"
		case transientPull.MatchString(m):
			return "image_pull_retrying"
		}
	}
	if s.Terminated.Reason == "OOMKilled" {
		return "oom_killed"
	}
	return ""
}
