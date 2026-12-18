# CI-PERF-02E — E1 R01 cold pair evidence

Status: R01_COLD_PAIR_OBSERVED / B_WARM_NOT_RUN / CUTOVER_HOLD.
Frozen source for both arms: de674ed1d33551514971bf62bfd63245c108c6a9.
A workflow commit b66f94dc56efa49847c40018e3cdc1d9992b0a5f; B workflow commit ef9950931a3915eb21dd876256b8e310c8555191.
Existing main CI remains authoritative. No deployment or changes to #289/#295.

| Metric | A serial cold | B parallel cold |
| --- | ---: | ---: |
| Run, attempt | [50302614980](https://github.com/Fan6512/una-seller/actions/runs/50302614980), 1 | [50319400979](https://github.com/Fan6512/una-seller/actions/runs/50319400979), 1 |
| Jobs successful | 6/6 | 14/14 |
| Workflow wall, creation to final mandatory job completion | 1604s | 532s |
| Longest backend job | 1571s | 490s |
| Sum of runner job durations | 1947s | 2525s |
| Job-step skips | 0 | 0 |

Observed wall reduction 1072s (66.8%), speed ratio 3.015x, runner-duration sum +578s (+29.7%). Runner-duration sum is not billing. B critical backend lanes: Meli Race 490s, Core 472s; WB pacing 306s, WB PG 294s, Media/S3 267s, WH/CS05 143s, restart 79s, PG guards 58s. This is one cold pair, not a median, causal attribution or formal E1 acceptance. Whole workflow target under 10m observed in this B run; 7m stretch not met.

Actual evidence:
- A backend/desktop logs and all ten B backend/desktop lane logs record same frozen source, Linux/X64, ubuntu26/20261214.36.1 and Chrome 159.0.8154.58. Go backend logs show Go 1.26.12 and PostgreSQL 17.12; both workflows pin Node 22.24.0 and same PostgreSQL image digest.
- A two experimental cache keys and B ten independent lane keys: all explicitly missed and saved. No Go cached package result lines in inspected logs. Warm restores not yet proven. Both arms retain 47/47 original verification step blocks per static comparison. Actual workflow jobs and steps all succeeded; WB D3.4B/D3.5 A-F 107/107 PASS, 0 SKIP and phase minima confirmed in both raw backend logs. This does not assert full per-case parity for every ordinary Go package; E2 remains pending.
- No shared cache deletion. Separate arm/lane namespaces. B uses 8 independent PG17 lanes; restart phases stay together.
- #289 HEAD 703c18e7 and #295 HEAD fbab9273 unchanged; both exact-head workflows complete successfully. Repo-wide active and queued workflow lists empty at final preflight; main unchanged. Recheck before next action.

Next action: rerun **all jobs** of B run 50319400979 as attempt 2 (warm exact-key requirement in the frozen workflow), then A run 50302614980 attempt 2 after B completes and isolation recheck. Current connected GitHub actions expose failed-job and single-job reruns only, not full-run rerun. Do not use partial reruns, alter the attempt gate or create a replacement workflow merely to work around this. Owner can use GitHub UI Re-run all jobs. No warm run triggered in this turn. Remaining R02/R03 cold and warm pairs, E2-E5 and required-check transition remain HOLD.
