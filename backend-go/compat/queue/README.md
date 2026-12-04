# Persistent queue oracle (1.1.19)

From the repository root, run `bash backend-go/compat/run-oracle.sh queue | diff - backend-go/compat/queue/release.json`, then `(cd backend-go && go test -race ./repository/sqlite -run TestQueue)`. Both implementations use a newly migrated synthetic database, never a deployment connection or runtime socket.

At fixed timestamps, replay a duplicate keyed trigger and an unkeyed coalesced trigger, race the lease boundary, recover an interrupted attempt, close and reopen storage, defer without spending an attempt, then settle the second attempt. Compare persisted rows, including the exact Python payload string, attempts, due times, cleared ownership and trigger chronology. Random live-owner tokens are not compared. The independent two-connection race, rollback injection and mutation fences are covered by the Go tests. This is a repository contract, not permission to start a production consumer.

## Version-check ingress

`bash backend-go/compat/run-oracle.sh fetch-ingress` starts with a migrated database from the pinned release. It records 11 manual, scheduled and webhook enqueue calls (including a claimed task, repeated source IDs, invalid subsets and a configuration edit) and replays them against the same pre-enqueue database in Go. Task IDs, sorted payload bytes, trigger count, retry budget and resource keys must match. No webhook HTTP request is authenticated here and neither implementation runs an upstream check.
