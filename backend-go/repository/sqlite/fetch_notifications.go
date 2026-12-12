package sqlite

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/notifications"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/templates"
)

// The tracker winner and individual channel winners may move independently.
func enqueueReleaseChanges(ctx context.Context, tx *sql.Tx, subscribers []notifications.Notifier, tracker string, before projection, current []observation, best *observation, now float64) error {
	previous := before.legacy
	if previous == nil {
		previous = groups(before.obs)
	}
	oldBest, err := before.winner(previous)
	if err != nil {
		return err
	}
	var sent []string
	notify := func(old, next *observation) error {
		if next == nil {
			return nil
		}
		s := next.summary
		v := str(s["version"])
		if slices.ContainsFunc(sent, func(prior string) bool { return sameVersion(prior, v) }) {
			return nil
		}
		digest := strings.TrimSpace(str(s["digest"]))
		event := "new_release"
		if old != nil && sameVersion(str(old.summary["version"]), v) {
			previousDigest := strings.TrimSpace(str(old.summary["digest"]))
			if previousDigest == "" || digest == "" || strings.EqualFold(previousDigest, digest) {
				return nil
			}
			event = "republish"
		}
		sent = append(sent, v)
		ids := notifications.ReleaseRecipients(subscribers, event)
		if len(ids) == 0 {
			return nil
		}
		id, _ := s["tracker_release_history_id"].(*int64)
		payload, err := notifications.MarshalRelease(id, templates.ReleasePayload{
			TrackerName: tracker, Version: v, Name: str(s["name"]), TagName: str(s["tag_name"]),
			TrackerType: next.snap.SourceType, ChannelName: str(firstValue(s["channel_name"], next.snap.Name)),
			Prerelease: s["prerelease"] == true, PublishedAt: s["published_at"], URL: str(s["url"]),
			Body: str(s["body"]), ArtifactDigest: digest,
		})
		if err != nil {
			return err
		}
		key := notifications.ReleaseDedupeKey(event, id, tracker, v, digest)
		_, err = enqueueReleaseTx(ctx, tx, ids, event, key, string(payload), now)
		return err
	}
	if err := notify(oldBest, best); err != nil {
		return err
	}
	// Display groups merge equal versions across sources; compare the actual channel selections.
	type channel struct {
		source int64
		name   string
	}
	key := func(o observation) channel {
		return channel{o.snap.SourceID, str(firstValue(o.summary["channel_name"], o.snap.Name))}
	}
	byChannel := map[channel]*observation{}
	for i := range before.obs {
		byChannel[key(before.obs[i])] = &before.obs[i]
	}
	for i := range before.legacy {
		old := &before.legacy[i].first
		byChannel[key(*old)] = old
	}
	for i := range current {
		o := &current[i]
		if k := key(*o); k.name != "" {
			if err := notify(byChannel[k], o); err != nil {
				return err
			}
		}
	}
	return nil
}
