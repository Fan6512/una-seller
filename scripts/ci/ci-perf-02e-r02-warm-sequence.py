#!/usr/bin/env python3
"""Owner-run R02 warm sequencer. Isolated experiment only; no production writes."""
import argparse
import json
import subprocess
import time

REPO = "Fan6512/una-seller"
ROOT = "repos/" + REPO
SOURCE = "de674ed1d33551514971bf62bfd63245c108c6a9"
BUSINESS = {289: "703c18e77b431304f7a27379d99a42cd91349ab9",
            295: "fbab9273f526f4c7206ecedcbc8e2b831c14c56d"}
ARMS = [
    (50356558819, "5274c098c592e4f965f56832624596d901329f50", 6, 2, "A"),
    (50353008680, "fc4cfd3f49d9338abc5b4757da8b92bf969828b3", 14, 10, "B"),
]
ACTIVE = ("queued", "in_progress", "waiting", "requested", "pending")

def gh(*args):
    p = subprocess.run(["gh", *args], check=True, capture_output=True,
                       text=True, encoding="utf-8", errors="replace")
    return p.stdout

def api(path):
    return json.loads(gh("api", ROOT + "/" + path))

def require(condition, message):
    if not condition:
        raise RuntimeError(message)

def run_info(arm):
    rid, sha, _, _, name = arm
    r = api(f"actions/runs/{rid}")
    require(r["head_sha"] == sha and r["head_branch"] ==
            "ci/ci-perf-02e-preflight-20261218" and r["event"] == "push"
            and r["name"] == f"CI-PERF-02E {name} {'serial' if name == 'A' else 'parallel'} R02",
            "Unexpected run identity")
    require(r["run_attempt"] in (1, 2), "Unexpected attempt")
    return r

def preflight(allowed=None):
    require(api("branches/main")["commit"]["sha"] == SOURCE, "Main changed")
    for number, sha in BUSINESS.items():
        p = api(f"pulls/{number}")
        require(p["head"]["sha"] == sha, f"PR #{number} HEAD changed")
        rr = api(f"actions/runs?head_sha={sha}&event=pull_request&per_page=100")
        require(0 < rr["total_count"] <= 100 and
                len(rr["workflow_runs"]) == rr["total_count"] and
                all(r["status"] == "completed" and r["conclusion"] == "success"
                    for r in rr["workflow_runs"]), f"PR #{number} CI HOLD")
    for status in ACTIVE:
        rr = api(f"actions/runs?status={status}&per_page=100")
        require(rr["total_count"] <= 100 and len(rr["workflow_runs"]) == rr["total_count"],
                "Incomplete repository run listing")
        require(all(r["id"] == allowed for r in rr["workflow_runs"]),
                "Other repository CI active; stop scheduling, do not cancel it")

def verify(arm, attempt):
    rid, _, count, cache_count, name = arm
    r = run_info(arm)
    require(r["run_attempt"] == attempt and r["status"] == "completed"
            and r["conclusion"] == "success", f"{name} attempt {attempt} not PASS")
    result = api(f"actions/runs/{rid}/attempts/{attempt}/jobs?per_page=100")
    jobs = result["jobs"]
    require(result["total_count"] == count and len(jobs) == count
            and len({j["name"] for j in jobs}) == count, "Unexpected job inventory")
    require(all(j["conclusion"] == "success" and j["steps"] and
                all(s["conclusion"] == "success" for s in j["steps"]) for j in jobs),
            "Job or step failure/skip")
    lanes = [j for j in jobs if any(s["name"] == "Verify cohort cache state"
                                    for s in j["steps"])]
    require(len(lanes) == cache_count, "Unexpected cache lane inventory")
    wb = False
    for j in lanes:
        log = gh("run", "view", str(rid), "--repo", REPO,
                 "--job", str(j["id"]), "--log")
        require(f"source={SOURCE} run={rid} attempt={attempt}" in log,
                "Missing frozen source evidence")
        key = f"ci-perf-02e-r02-{name.lower()}-"
        if attempt == 1:
            require("Cache not found for input keys: " + key in log and
                    "Cache saved with key: " + key in log, "Missing cold evidence")
        else:
            require("cohort_cache_hit=true" in log and
                    "Cache restored from key: " + key in log, "Missing exact warm evidence")
        import re
        require(not re.search(r"\bok\s+\S+\s+\(cached\)", log),
                "Unexpected Go result cache")
        wb |= "107/107 PASS, 0 SKIP" in log
    require(wb, "Missing WB evidence")
    print(f"{name} attempt {attempt}: {count}/{count} PASS; {cache_count} cache lanes verified",
          flush=True)

def wait_for(arm, attempt):
    deadline = time.monotonic() + 3600
    while time.monotonic() < deadline:
        preflight(allowed=arm[0])
        r = run_info(arm)
        if r["run_attempt"] == attempt and r["status"] == "completed":
            verify(arm, attempt)
            return
        require(r["run_attempt"] <= attempt, "Unexpected concurrent rerun")
        time.sleep(30)
    raise RuntimeError("Observation timeout; no cancellation or further scheduling")

def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--execute", action="store_true",
                   help="Authorize full warm reruns of only the two pinned R02 runs")
    args = p.parse_args()
    a, b = ARMS
    if not args.execute:
        print("Read-only preflight. Use --execute to wait for A cold then run A warm and B warm.")
        for arm in ARMS:
            r = run_info(arm)
            print(arm[4], r["run_attempt"], r["status"], r["conclusion"])
        return
    # Never initiate another attempt if an existing warm attempt is visible.
    # R02 B cold was completed before A cold was triggered.
    if run_info(b)["run_attempt"] == 1:
        verify(b, 1)
    for arm in ARMS:
        r = run_info(arm)
        if r["run_attempt"] == 2:
            wait_for(arm, 2)
            continue
        wait_for(arm, 1)
        preflight()
        require(run_info(arm)["run_attempt"] == 1, "Concurrent rerun detected")
        print(f"Starting {arm[4]} full warm attempt; debug disabled", flush=True)
        gh("run", "rerun", str(arm[0]), "--repo", REPO)
        wait_for(arm, 2)
    preflight()
    print("R02 warm arms verified. Stop here; E1/E2/E3 review and cutover HOLD.")

if __name__ == "__main__":
    main()
