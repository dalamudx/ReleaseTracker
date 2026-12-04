# 1.1.19 maintenance-window evidence

Run `bash backend-go/compat/run-oracle.sh schedule | diff - backend-go/compat/schedule/release.json`. The published image runs its own scheduler, pre-write check and cleanup segment planner. The only fake dependencies supply a frozen clock, a saved timezone and an unstarted mutation. No runtime adapter is constructed.

For Monday 23:00–02:00 in America/New_York, a Monday 01:00 automatic mutation passes the original write gate; Tuesday 01:00 fails it. History cleanup, scheduled in advance, does the opposite. The upgraded automatic update rule uses the **current weekday and clock in the selected time zone**, not the day when the interval opened. Thus both Monday 01:00 and Monday 23:00 qualify, but Tuesday 01:00 does not. No schedule rewrite or additional opt-in is needed.

The Go wake-up is the next actual eligible instant (rounded up to seconds), not permission to skip the write-time check. Unlike the baseline it can wake at Monday midnight, skips missing spring clock times, and never reports a negative delay in a repeated autumn hour. The original image output is kept unchanged. History cleanup is not authorization to deploy.
