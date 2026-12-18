# CI-PERF-02E — E1 R01 completed paired evidence

Status: R01_PASS / R02_READY / CUTOVER_HOLD. Frozen source de674ed1d33551514971bf62bfd63245c108c6a9.
Cold evidence: [R01 cold report](CI-PERF-02E-E1-R01-COLD-EVIDENCE.md).
Order: A cold, B cold, B warm, A warm. All four attempts succeeded. No job-step failures or skips.

| Metric | A cold | B cold | A warm | B warm |
| --- | ---: | ---: | ---: | ---: |
| Run | [50302614980/1](https://github.com/Fan6512/una-seller/actions/runs/50302614980/attempts/1) | [50319400979/1](https://github.com/Fan6512/una-seller/actions/runs/50319400979/attempts/1) | [50302614980/2](https://github.com/Fan6512/una-seller/actions/runs/50302614980/attempts/2) | [50319400979/2](https://github.com/Fan6512/una-seller/actions/runs/50319400979/attempts/2) |
| Wall seconds (start to last mandatory job completion) | 1604 | 532 | 1386 | 464 |
| Longest backend job seconds | 1571 | 490 | 1351 | 432 |
| Runner duration sum seconds | 1947 | 2525 | 1823 | 2031 |
| Job success | 6/6 | 14/14 | 6/6 | 14/14 |
| WB D3.4B/D3.5 A-F | 107/107 | 107/107 | 107/107 | 107/107 |

Warm A final job completed 17:21:55Z (run updated 17:21:56Z); wall from 16:58:49Z = 1386s. Previous chat used run updated timestamp 1387s. Warm B final job completed 16:44:21Z from 16:36:37Z = 464s. Use final mandatory job completion uniformly. Cold wall reduction 66.83%, warm 66.52%; one pair per cohort, no median acceptance. Runner durations are not billing. Backend longest job is not dependency-inclusive critical path; E3 will calculate separately.

Warm actual logs: A 2/2 and B 10/10 exact experimental cache hits; frozen source confirmed in all measured lanes, no cached Go package result lines in inspected logs; WB phase minima and 107/107 PASS 0 SKIP confirmed. A and B attempt 2 were full workflow reruns initiated by owner. No test or threshold edits. E2 exhaustive actual coverage parity remains pending.

R02 reverse order: B cold, A cold, A warm, B warm. R02 workflows clone R01 with only round identity/path/cache namespace/diagnostic labels changed. Keep same source, verification blocks and toolchains. Never overlap workflows or business CI; recheck main and #289/#295 before each launch. R03 repeats R01 order. All results including failures retained. No changes to required checks, main, business PRs or production.
