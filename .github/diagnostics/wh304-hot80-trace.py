from pathlib import Path
import sys

root = Path(sys.argv[1]) / "backend/internal/notifications"

def replace_once(source, old, new):
    if source.count(old) != 1:
        raise SystemExit(f"expected exactly one source anchor: {old[:90]!r}")
    return source.replace(old, new, 1)

p = root / "performance_review_helpers_test.go"
s = p.read_text()
for old, new in [
    ('w.Header().Set("X-Perf-Backend", fmt.Sprint(trace.backendPID))',
     '''w.Header().Set("X-Perf-Backend", fmt.Sprint(trace.backendPID))
if !trace.commitAt.IsZero() {
    w.Header().Set("X-Perf-Commit-At", fmt.Sprint(trace.commitAt.UnixNano()))
    w.Header().Set("X-Perf-Commit-Elapsed", fmt.Sprint(trace.commit.Nanoseconds()))
}'''),
    ("backendPID                                 uint32", "backendPID                                 uint32\ncommitAt time.Time"),
    ('case data.SQL == "commit":\n\t\t\ttrace.stage = "commit"', 'case data.SQL == "commit":\n\t\t\ttrace.stage = "commit"\ntrace.commitAt = now'),
]:
    s = replace_once(s, old, new)
p.write_text(s)

p = root / "performance_commercial_test.go"
s = p.read_text()
for old,new in [
    ('"strings"\n','"strings"\n"strconv"\n'),
    ('\tphases  string\n}', '''\tphases  string
backendPID int
commitAt, commitElapsed int64
}

type hot80CommitSample struct {
    PID int `json:"pid"`
    WaitType string `json:"wait_type"`
    WaitEvent string `json:"wait_event"`
}

type hot80CommitSampleSet struct {
    from, to int64
    rows []hot80CommitSample
}'''),
    ('resp.Body.Close()\n\t\t\tresults[i]', '''resp.Body.Close()
        pid, _ := strconv.Atoi(resp.Header.Get("X-Perf-Backend"))
        commitAt, _ := strconv.ParseInt(resp.Header.Get("X-Perf-Commit-At"), 10, 64)
        commitElapsed, _ := strconv.ParseInt(resp.Header.Get("X-Perf-Commit-Elapsed"), 10, 64)
        results[i]'''),
    ('phases: resp.Header.Get("X-Perf-Phases")}', 'phases: resp.Header.Get("X-Perf-Phases"), backendPID: pid, commitAt: commitAt, commitElapsed: commitElapsed}'),
    ('var samples, blocked, maxWaiters, rowBlocked, ioWait, walWait int', '''var samples, blocked, maxWaiters, rowBlocked, ioWait, walWait int
var boundedSamples []hot80CommitSampleSet
var sampleOverflow int'''),
    ('var waiting, rows, io, wal int\n\t\t\t\t\t\t', '''var waiting, rows, io, wal int
var active []hot80CommitSample
from := time.Now().UnixNano()
'''),
    ("""count(*) FILTER (WHERE wait_event LIKE 'WAL%')::int
							FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid()`).Scan(&waiting, &rows, &io, &wal)""",
     """count(*) FILTER (WHERE wait_event LIKE 'WAL%')::int,
       COALESCE(jsonb_agg(jsonb_build_object('pid',pid,'wait_type',coalesce(wait_event_type,''),'wait_event',coalesce(wait_event,'')))
         FILTER (WHERE state='active' AND lower(btrim(query,' ;'))='commit'), '[]'::jsonb)
       FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND backend_type='client backend'`).Scan(&waiting, &rows, &io, &wal, &active)
to := time.Now().UnixNano()"""),
    ('\t\t\t\t\t\tsamples++', '''if len(active) != 0 {
    if len(boundedSamples) < 4096 {
        boundedSamples = append(boundedSamples, hot80CommitSampleSet{from: from, to: to, rows: active})
    } else {
        sampleOverflow++
    }
}
samples++'''),
    ('\t\t\tperfCommercialCheck(t, ctx, p, tc.name, requests, results, expected)', '''t.Logf("WH304_TRACE sampled_active_commit_windows=%d overflow=%d", len(boundedSamples), sampleOverflow)
for idx, result := range results {
    if result.reason != "persistence_unresolved" && result.reason != "transport_unresolved" {
        continue
    }
    matches := 0
    for _, window := range boundedSamples {
        // A sample must fit wholly inside this attempt's recorded COMMIT
        // interval. The PID alone can be reused for another transaction.
        if result.commitAt <= 0 || result.commitElapsed <= 0 || window.from < result.commitAt || window.to > result.commitAt+result.commitElapsed {
            continue
        }
        for _, sample := range window.rows {
            if sample.PID != result.backendPID {
                continue
            }
            matches++
            if matches <= 64 {
                t.Logf("WH304_TRACE_WAIT request=%d pid=%d since_commit=%s wait_type=%q event=%q", idx, sample.PID, time.Duration(window.from-result.commitAt), sample.WaitType, sample.WaitEvent)
            }
        }
    }
    t.Logf("WH304_TRACE_RESULT request=%d pid=%d HTTP=%d reason=%s phases=%s commit_ns=%d matching_samples=%d", idx, result.backendPID, result.status, result.reason, result.phases, result.commitElapsed, matches)
}
perfCommercialCheck(t, ctx, p, tc.name, requests, results, expected)'''),
]:
    s = replace_once(s, old, new)
p.write_text(s)
