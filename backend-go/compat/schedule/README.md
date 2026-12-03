# 1.1.19 maintenance-window evidence

Run `bash backend-go/compat/run-oracle.sh schedule | diff - backend-go/compat/schedule/release.json`. The published image runs its own scheduler, pre-write check and cleanup segment planner. The only fake dependencies supply a frozen clock, a saved timezone and an unstarted mutation. No runtime adapter is constructed.

For Monday 23:00–02:00 in America/New_York, a Monday 01:00 automatic mutation passes the original write gate; Tuesday 01:00 fails it. History cleanup, scheduled in advance, does the opposite. During the fall overlap a 01:30 start can give a negative delay in the second 01:10; the baseline write gate remains closed. Do not interpret `delay <= 0` as authorization. `UntilWindow` characterizes the original predicate; it must not silently expand approved mutation hours. A change to use opening-day authorization would need an explicit upgrade decision for existing schedules.
