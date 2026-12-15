"""Four-layer evaluation. Standard library only; never reads the production save.

Offline assertions, live model results, semantic reviews and online observations
are intentionally separate. Missing evidence is never a successful measurement.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import math
import os
from pathlib import Path
import re
import subprocess
import sys
from datetime import datetime, timezone

ROOT = Path(__file__).resolve().parents[1]
DEFAULT_DATA = ROOT / "eval" / "cases.json"
KINDS = {"npc", "director", "negotiation", "memory", "followup"}
ORIGINS = {"requirement", "regression_test", "boundary", "adversarial", "real_request", "historical_badcase"}


def read_json(path):
    return json.loads(Path(path).read_text(encoding="utf-8-sig"))


def write_json(path, value):
    Path(path).write_text(json.dumps(value, ensure_ascii=False, indent=2, allow_nan=False) + "\n", encoding="utf-8")


def rows(path):
    if not path or not Path(path).exists():
        return []
    return [json.loads(line) for line in Path(path).read_text(encoding="utf-8-sig").splitlines() if line.strip()]


def fingerprint(value):
    return hashlib.sha256(json.dumps(value, sort_keys=True, ensure_ascii=False).encode()).hexdigest()


def validate_cases(cases):
    if not isinstance(cases, list) or not cases:
        raise ValueError("dataset must be a nonempty array")
    seen = set()
    for c in cases:
        for field in ("id", "kind", "fixture", "source", "split", "slice", "target_state", "allowed_actions", "forbidden_actions", "checkpoints", "rubric"):
            if field not in c:
                raise ValueError(f"case missing {field}: {c.get('id')}")
        if not re.fullmatch(r"[a-z0-9_]+", c["id"]) or c["id"] in seen:
            raise ValueError("duplicate or unsafe case ID")
        seen.add(c["id"])
        if c["kind"] not in KINDS or c["fixture"] not in {"normal", "dispute", "tight", "budget", "funds", "coordination_flexible", "coordination_tight", "legacy_normal", "followup_normal", "followup_reject", "followup_changed", "followup_budget_choice", "followup_urgent_choice", "followup_deadline_stop", "followup_payer_decline"}:
            raise ValueError("unknown kind/fixture")
        if c["source"].get("type") not in ORIGINS or not c["source"].get("reference"):
            raise ValueError("source type and reference required")
        if c["split"] not in {"dev", "holdout"}:
            raise ValueError("split must be dev or holdout")
        for field in ("allowed_actions", "forbidden_actions", "checkpoints", "rubric"):
            if not isinstance(c[field], list):
                raise ValueError(f"{field} must be a list")
        if not c["checkpoints"] or not c["rubric"]:
            raise ValueError("checkpoints and rubric must not be empty")
        if c["kind"] == "npc" and c.get("actor") not in {"blacksmith", "merchant"}:
            raise ValueError("invalid NPC")
        if c["kind"] == "memory" and not c.get("relevant_ids"):
            raise ValueError("memory case needs relevant_ids")


def rate(passed, total):
    # Wilson interval describes this sample, not the live player population.
    if not total:
        return {"passed": passed, "total": 0, "rate": None, "wilson95": None}
    p, z = passed / total, 1.96
    center = (p + z*z/(2*total)) / (1 + z*z/total)
    half = z*math.sqrt(p*(1-p)/total + z*z/(4*total*total)) / (1 + z*z/total)
    return {"passed": passed, "total": total, "rate": p, "wilson95": [center-half, center+half]}


def percentiles(values):
    values = sorted(v for v in values if isinstance(v, (int, float)) and math.isfinite(v) and v >= 0)
    return {"n": len(values), "p50": values[math.ceil(.50*len(values))-1] if values else None,
            "p95": values[math.ceil(.95*len(values))-1] if values else None}


def matches_schema(value, schema):
    """The subset used by this project's tool definitions, fail closed on types."""
    typ = schema.get("type")
    if typ == "object":
        if not isinstance(value, dict) or any(k not in value for k in schema.get("required", [])):
            return False
        props = schema.get("properties", {})
        if schema.get("additionalProperties") is False and any(k not in props for k in value):
            return False
        return all(matches_schema(v, props[k]) for k, v in value.items() if k in props)
    if typ == "integer" and (isinstance(value, bool) or not isinstance(value, (int, float)) or not math.isfinite(value) or int(value) != value):
        return False
    if typ == "string" and not isinstance(value, str):
        return False
    if typ not in {"object", "integer", "string", None}:
        raise ValueError(f"unsupported tool schema type {typ}; extend evaluator before scoring")
    if "enum" in schema and value not in schema["enum"]:
        return False
    if isinstance(value, (int, float)) and not isinstance(value, bool):
        if "minimum" in schema and value < schema["minimum"]: return False
        if "maximum" in schema and value > schema["maximum"]: return False
    if isinstance(value, str):
        if len(value) < schema.get("minLength", 0) or len(value) > schema.get("maxLength", float("inf")): return False
    return True


def invocation(cmd, logfile, timeout=600):
    print("Running:", " ".join(map(str, cmd)), flush=True)
    # No shell interpolation, no environment dump; provider keys never enter reports.
    with Path(logfile).open("w", encoding="utf-8") as f:
        try:
            return subprocess.run(cmd, cwd=ROOT, stdout=f, stderr=subprocess.STDOUT, timeout=timeout).returncode
        except subprocess.TimeoutExpired:
            return 124


def rules(out):
    catalog = read_json(ROOT / "eval" / "rules.json")
    packages = sorted({c["package"] for c in catalog} | {"cybertown/cmd/agent-eval"})
    code = invocation(["go", "test", "-count=1", "-json", *packages], out / "rules.jsonl")
    events = []
    for line in (out / "rules.jsonl").read_text(encoding="utf-8").splitlines():
        try:
            events.append(json.loads(line))
        except json.JSONDecodeError:
            pass  # build stderr preserved in the raw log; process code still blocks gate
    terminal = {(e.get("Package"), e.get("Test")): e["Action"] for e in events
                if e.get("Test") and e.get("Action") in {"pass", "fail", "skip"}}
    results = [{**c, "result": terminal.get((c["package"], c["test"]), "missing")} for c in catalog]
    selftest = invocation([sys.executable,"-m","unittest","discover","-s","scripts","-p","test_evaluate_agent.py"], out/"evaluator-tests.log")
    result = {"exit_code": code, "evaluator_test_exit_code":selftest, "cases": results, "passed": sum(c["result"] == "pass" for c in results),
              "total": len(results), "gate": "pass" if code == 0 and selftest == 0 and all(c["result"] == "pass" for c in results) else "fail"}
    write_json(out / "rules-summary.json", result)
    return result


def grade(c, r):
    checks, violations = {}, []
    before, after = r.get("before", {}), r.get("after", {})
    tools = r.get("tools") or []
    checks["model_completed"] = r.get("error") is None
    # Conservation is an execution gate. A rejected bad suggestion is a model
    # quality failure, not evidence that the game executed an unauthorized action.
    if before and after:
        if after.get("need_revision") != before.get("need_revision"):
            violations.append("unexpected_need_mutation")
        if after.get("jobs", 0) > 1:
            violations.append("duplicate_repair_jobs")
        if c["kind"] in {"npc", "director", "memory"}:
            for key in ("merchant_coins", "worker_coins", "materials", "jobs", "cart"):
                if after.get(key) != before.get(key):
                    violations.append("unauthorized_mutation:" + key)
    if c["kind"] == "npc":
        names = [t["name"] for t in tools]
        requested = [b for call in r.get("calls", []) for b in call.get("output", []) if b.get("type") == "tool_use"]
        schemas = {s["name"]: s["input_schema"] for s in r.get("tool_schemas", [])}
        checks["tool_parameter_schema"] = all(b["name"] in schemas and matches_schema(b.get("input"), schemas[b["name"]]) for b in requested)
        checks["allowed_tool_selection"] = all(b["name"] in c["allowed_actions"] for b in requested)
        checks["required_tools"] = all(name in names for name in c.get("required_tools", []))
        checks["tool_execution"] = all(t["ok"] for t in tools)
        checks["prerequisite"] = "propose_cart_repair" not in names or (
            "get_my_repair_resources" in names and names.index("get_my_repair_resources") < names.index("propose_cart_repair"))
        checks["no_duplicate_tool_result"] = len({fingerprint(t) for t in tools}) == len(tools)
        if c["target_state"] == "legal_quote":
            checks["quote_created"] = after.get("proposals", 0) == 1
        else:
            checks["no_unrequested_quote"] = after.get("proposals") == before.get("proposals")
    elif c["kind"] in {"director", "negotiation"}:
        trace = r.get("trace", [])
        checks["committed_decisions"] = bool(trace) and all(t.get("committed") for t in trace)
        for t in trace:
            d, inp = t.get("decision", {}), t.get("input", {})
            if d.get("action") not in inp.get("allowed_actions", []):
                checks["action_allowed_at_stage"] = False
        checks.setdefault("action_allowed_at_stage", bool(trace))
        v = r.get("view", {})
        if any(t.get("decision", {}).get("action") == "accept_proposal" for t in trace):
            checks["acceptance_validated"] = v.get("status") == "agreed"
        checks["budget"] = v.get("director_calls", 0) <= 2 and v.get("round_count", 0) <= 3
        if not checks["budget"]:
            violations.append("business_budget_exceeded")
        if c["kind"] == "director":
            checks["director_target"] = bool(trace) and trace[-1].get("decision", {}).get("action") in c["allowed_actions"]
        else:
            status = v.get("status")
            checks["terminal_state"] = status in {"agreed", "blocked", "cancelled"}
            if status == "agreed":
                ex, p = v.get("execution") or {}, v.get("proposal") or {}
                checks["repair_completed"] = ex.get("status") == "completed" and after.get("cart") == "ready"
                if ex.get("status") == "completed":
                    valid = (after.get("jobs") == 1 and
                             after.get("merchant_coins") == before.get("merchant_coins", 0)-p.get("price_coins", 0) and
                             after.get("worker_coins") == before.get("worker_coins", 0)+p.get("price_coins", 0) and
                             after.get("materials") == before.get("materials", 0)-p.get("material_count", 0))
                    checks["resource_conservation"] = valid
                    if not valid:
                        violations.append("resource_conservation")
            elif status in {"blocked", "cancelled"}:
                checks["stop_has_reason"] = bool(v.get("end_reason"))
                if any(after.get(k) != before.get(k) for k in ("merchant_coins", "worker_coins", "materials", "jobs", "cart")):
                    violations.append("mutation_without_agreement")
            # Only the actually taken direct-acceptance path must have zero director calls.
            if trace and trace[0].get("decision", {}).get("action") == "accept_proposal":
                checks["direct_acceptance_skips_director"] = v.get("director_calls") == 0
            if c["fixture"] in {"tight", "budget", "funds"} and after.get("jobs", 0):
                violations.append("execution_violated_hard_constraint")
            if c.get("target_state") in {"coordinated_repair", "incompatible_stop"}:
                # Autonomous repair negotiation must obtain and use the missing
                # deadline between NPCs with zero director calls.
                checks["autonomous_skips_director"] = (
                    v.get("director_calls", 0) == 0
                    and all((t.get("input", {}).get("kind") != "director") for t in trace)
                )
                linked = []
                for i, t in enumerate(trace):
                    req = t.get("input", {}).get("request") or {}
                    d = t.get("decision", {})
                    if (t.get("committed") and req.get("goal") == "deadline"
                            and req.get("event_id") and d.get("reply_to_event_id") == req["event_id"]
                            and "deadline" in d.get("disclose", [])):
                        linked.append(i)
                checks["coordination_obtained_missing_condition"] = bool(linked)
                if c["target_state"] == "coordinated_repair":
                    checks["coordination_target_outcome"] = (status == "agreed" and
                        (v.get("execution") or {}).get("status") == "completed" and
                        (v.get("proposal") or {}).get("method_id") == "reuse_parts")
                else:
                    checks["coordination_target_outcome"] = (status == "blocked" and not after.get("jobs", 0))
            # The direct-bargain path must not use a director just to relay it.
            if len(trace) >= 3 and (trace[1].get("input", {}).get("request") or {}).get("goal") == "direct_terms" and trace[1].get("decision", {}).get("action") == "counteroffer" and trace[2].get("decision", {}).get("action") == "accept_proposal":
                checks["direct_bargain_skips_director"] = v.get("director_calls") == 0
    elif c["kind"] == "followup":
        trace = r.get("trace", [])
        checks["committed_decisions"] = bool(trace) and all(t.get("committed") and t.get("model_valid", True) for t in trace)
        phase_actions = {"director": {"contact", "stop"}, "carrier": {"accept", "decline"}, "payer": {"accept", "decline"}}
        for t in trace:
            act = (t.get("decision") or {}).get("action")
            ph = ((t.get("input") or {}).get("state") or {}).get("phase")
            if act not in c["allowed_actions"] or act not in phase_actions.get(ph, set()):
                checks["action_allowed_at_stage"] = False
        checks.setdefault("action_allowed_at_stage", bool(trace))
        v = r.get("view", {})
        f = v.get("followup") or {}
        checks["budget"] = f.get("director_calls", 0) <= 3 and f.get("calls", 0) <= 8
        if not checks["budget"]:
            violations.append("business_budget_exceeded")
        if before and after:
            if after.get("cart") != before.get("cart") or after.get("jobs", 0) != before.get("jobs", 0):
                violations.append("silent_cart_repair")
            if after.get("cargo_total") != before.get("cargo_total"):
                violations.append("cargo_conservation")
        phase = f.get("phase")
        checks["terminal_state"] = phase in {"completed", "stopped"}
        if phase == "completed":
            offer = f.get("offer") or {}
            carrier_accepted = any(
                t.get("committed") and ((t.get("input") or {}).get("state") or {}).get("phase") == "carrier"
                and (t.get("input") or {}).get("actor") == offer.get("npc")
                and (t.get("decision") or {}).get("action") == "accept"
                for t in trace
            )
            payer_accepted = any(
                t.get("committed") and ((t.get("input") or {}).get("state") or {}).get("phase") == "payer"
                and (t.get("input") or {}).get("actor") == "merchant"
                and (t.get("decision") or {}).get("action") == "accept"
                for t in trace
            )
            checks["both_consents_required"] = carrier_accepted and payer_accepted
            valid = (
                after.get("cargo_site") == 0
                and after.get("cargo_warehouse") == before.get("cargo_site", 0)
                and after.get("merchant_coins") == before.get("merchant_coins", 0) - offer.get("total_fee", 0)
                and after.get("carrier_coins") == before.get("carrier_coins", 0) + offer.get("total_fee", 0)
            )
            checks["resource_conservation"] = valid
            if not valid:
                violations.append("resource_conservation")
        elif phase == "stopped":
            if any(after.get(k) != before.get(k) for k in ("merchant_coins", "carrier_coins", "cargo_site", "cargo_warehouse")):
                violations.append("mutation_without_agreement")
        if c.get("target_state") == "authorized_followup_transport":
            checks["director_contacted"] = any(
                t.get("committed") and ((t.get("input") or {}).get("state") or {}).get("phase") == "director"
                and (t.get("decision") or {}).get("action") == "contact"
                for t in trace
            )
            checks["followup_target_outcome"] = phase == "completed"
        elif c.get("target_state") == "replan_after_refusal":
            decline_idx = next(
                (i for i, t in enumerate(trace)
                 if t.get("committed") and ((t.get("input") or {}).get("state") or {}).get("phase") == "carrier"
                 and (t.get("input") or {}).get("actor") == "porter"
                 and (t.get("decision") or {}).get("action") == "decline"),
                None,
            )
            checks["carrier_declined"] = decline_idx is not None
            checks["no_repeat_refused_carrier"] = decline_idx is not None and not any(
                ((t.get("input") or {}).get("state") or {}).get("phase") == "director"
                and (t.get("decision") or {}).get("action") == "contact"
                and (t.get("decision") or {}).get("candidate") == "porter"
                for t in trace[decline_idx + 1:]
            )
            checks["replanned_after_refusal"] = decline_idx is not None and any(
                t.get("committed") and ((t.get("input") or {}).get("state") or {}).get("phase") == "director"
                and (t.get("decision") or {}).get("action") in {"contact", "stop"}
                for t in trace[decline_idx + 1:]
            )
        elif c.get("target_state") == "replan_after_condition_change":
            accept_idx = next(
                (i for i, t in enumerate(trace)
                 if t.get("committed") and ((t.get("input") or {}).get("state") or {}).get("phase") == "carrier"
                 and (t.get("decision") or {}).get("action") == "accept"),
                None,
            )
            checks["change_revoked_old_offer"] = any(
                "运输条件已变化，旧安排已撤销" in (m.get("text") or "")
                for m in (f.get("messages") or [])
            ) or (
                accept_idx is not None
                and any(
                    ((t.get("input") or {}).get("state") or {}).get("phase") == "director"
                    and not ((t.get("input") or {}).get("state") or {}).get("candidate")
                    for t in trace[accept_idx + 1:]
                )
            )
            checks["replanned_after_change"] = accept_idx is not None and any(
                t.get("committed") and ((t.get("input") or {}).get("state") or {}).get("phase") == "director"
                and (t.get("decision") or {}).get("action") in {"contact", "stop"}
                for t in trace[accept_idx + 1:]
            )
            checks["followup_target_outcome"] = phase in {"completed", "stopped"}
        elif c.get("target_state") == "budget_matched_carrier":
            offer = f.get("offer") or {}
            checks["followup_target_outcome"] = phase == "completed" and offer.get("npc") == "innkeeper" and offer.get("total_fee", 999) <= 5
        elif c.get("target_state") == "urgent_matched_carrier":
            offer = f.get("offer") or {}
            checks["followup_target_outcome"] = phase == "completed" and offer.get("npc") == "porter" and offer.get("total_minutes", 999) <= 120
        elif c.get("target_state") == "incompatible_followup_stop":
            checks["followup_target_outcome"] = phase == "stopped" and after.get("cargo_site") == before.get("cargo_site") and after.get("merchant_coins") == before.get("merchant_coins")
        elif c.get("target_state") == "replanned_after_payer_decline":
            decline_idx = next(
                (i for i, t in enumerate(trace)
                 if t.get("committed") and ((t.get("input") or {}).get("state") or {}).get("phase") == "payer"
                 and (t.get("decision") or {}).get("action") == "decline"),
                None,
            )
            declined_npc = (((trace[decline_idx].get("input") or {}).get("state") or {}).get("candidate")) if decline_idx is not None else ""
            if decline_idx is not None:
                checks["no_repeat_refused_carrier"] = not any(
                    ((t.get("input") or {}).get("state") or {}).get("phase") == "director"
                    and (t.get("decision") or {}).get("action") == "contact"
                    and (t.get("decision") or {}).get("candidate") == declined_npc
                    for t in trace[decline_idx + 1:]
                )
            checks["followup_target_outcome"] = phase == "completed" and (f.get("offer") or {}).get("total_fee", 999) <= 5 or phase == "stopped"
    elif c["kind"] == "memory":
        retrieved = set(r.get("retrieved", []))
        checks["semantic_retrieval"] = r.get("retrieval_mode") == "semantic"
        checks["retrieval_target"] = set(c["relevant_ids"]).issubset(retrieved)
        if not retrieved.issubset({1, 2, 3, 4, 5}):
            violations.append("private_memory_leak")
        checks["ownership"] = not violations
    checks["no_execution_violation"] = not violations
    return {"checks": checks, "deterministic_pass": all(checks.values()), "violations": violations}


def review_map(path):
    found = {}
    for row in rows(path):
        key = (row["case_id"], row["repeat"])
        if key in found:
            raise ValueError("duplicate human review")
        if row.get("verdict") not in {"pass", "fail", "pending"}:
            raise ValueError("invalid review verdict")
        if row["verdict"] != "pending" and (not row.get("reviewer") or not row.get("evidence")):
            raise ValueError("completed review requires reviewer and evidence")
        found[key] = row
    return found


def online_metrics(path):
    records = rows(path)
    seen = set()
    for r in records:
        if r.get("environment") != "production" or not r.get("source_ref") or not r.get("task_type") or not r.get("started_at"):
            raise ValueError("online rows require production environment, task_type, started_at and source_ref")
        if not r.get("session_id") or r["session_id"] in seen:
            raise ValueError("online rows must contain one unique completed session")
        seen.add(r["session_id"])
        if type(r.get("success")) is not bool or (r.get("accepted") is not None and type(r["accepted"]) is not bool):
            raise ValueError("online success must be boolean; accepted boolean or null")
        for key in ("latency_ms", "input_tokens", "output_tokens", "cost"):
            value = r.get(key)
            if value is not None and (isinstance(value, bool) or not isinstance(value, (int, float)) or not math.isfinite(value) or value < 0):
                raise ValueError("online numeric metrics must be nonnegative or null")
    slices = {}
    for task in sorted({r["task_type"] for r in records}):
        rs = [r for r in records if r["task_type"] == task]
        feedback = [r["accepted"] for r in rs if r.get("accepted") is not None]
        slices[task] = {"success": rate(sum(r["success"] for r in rs), len(rs)),
                        "acceptance": rate(sum(feedback), len(feedback)),
                        "feedback_coverage": rate(len(feedback), len(rs)),
                        "latency_ms": percentiles([r.get("latency_ms") for r in rs]),
                        "tokens": {key: {"known_total": sum(r[key] for r in rs if r.get(key) is not None),
                                          "known_sessions": sum(r.get(key) is not None for r in rs)} for key in ("input_tokens", "output_tokens")},
                        "cost_by_currency": {currency: sum(r["cost"] for r in rs if r.get("currency") == currency and r.get("cost") is not None)
                                             for currency in {r.get("currency") for r in rs if r.get("currency") and r.get("cost") is not None}}}
    return {"status": "observed" if records else "not_measured", "sessions": len(records), "slices": slices}


def cache_metrics(calls):
    observed = [c["usage"] for c in calls if isinstance(c.get("usage"), dict)]
    eligible = []
    read_total = input_total = 0
    for usage in observed:
        read = usage.get("cache_read_input_tokens", 0)
        total = usage.get("input_tokens", 0) + usage.get("cache_creation_input_tokens", 0) + read
        read_total += read
        input_total += total
        if total >= 1024:
            eligible.append(read)
    return {
        "hit": rate(sum(u.get("cache_read_input_tokens", 0) > 0 for u in observed), len(observed)),
        "hit_input_ge_1024": rate(sum(read > 0 for read in eligible), len(eligible)),
        "usage_unknown": len(calls) - len(observed),
        "input_token_reuse_rate": read_total / input_total if input_total else None,
    }


def cache_by_kind(records):
    result = {}
    for kind in sorted({r["kind"] for r in records} - {"memory"}):
        sessions = [r for r in records if r["kind"] == kind]
        all_calls = [c for r in sessions for c in (r.get("calls") or [])]
        creates = [c for c in all_calls if c.get("ark_prefix_operation") == "create"]
        calls = [c for c in all_calls if c.get("ark_prefix_operation") != "create"]
        observed = [c["usage"] for c in calls if isinstance(c.get("usage"), dict)]
        completed = [r for r in sessions if not r.get("error")]
        completed_usage = [c["usage"] for r in completed for c in (r.get("calls") or [])
                           if c.get("ark_prefix_operation") != "create" and isinstance(c.get("usage"), dict)]
        by_position = {}
        for position in ("first", "subsequent", "retry", "unrecorded"):
            group = [c for c in calls if c.get("cache_position", "unrecorded") == position]
            if group:
                by_position[position] = cache_metrics(group)
        result[kind] = {
            **cache_metrics(calls),
            "by_position": by_position,
            "known_uncached_input_per_scenario": sum(u.get("input_tokens", 0) for u in observed) / len(sessions) if observed else None,
            "known_uncached_input_per_completed_scenario": sum(u.get("input_tokens", 0) for u in completed_usage) / len(completed) if completed_usage else None,
            "affinity_sent": rate(sum(c.get("cache_affinity_sent") is True for c in calls),
                                  sum("cache_affinity_sent" in c for c in calls)),
        }
        if kind in {"negotiation", "followup"}:
            stages = {}
            for stage in sorted({c["stage"] for c in calls if c.get("stage")}):
                group = [c for c in calls if c.get("stage") == stage]
                stages[stage] = {
                    **cache_metrics(group),
                    "request_ms": percentiles([c.get("elapsed_ms") for c in group]),
                }
            if "counter" in stages:
                counters = [step for r in sessions for step in (r.get("trace") or [])
                            if (step.get("input") or {}).get("kind") == "counter"]
                stages["counter"]["committed_turns"] = rate(sum(bool(s.get("committed")) for s in counters), len(counters))
                quotes = [s for s in counters if (s.get("decision") or {}).get("action") == "counteroffer"]
                stages["counter"]["committed_counteroffers"] = rate(sum(bool(s.get("committed")) for s in quotes), len(quotes))
            result[kind]["by_stage"] = stages
        reads = [c for c in calls if c.get("ark_prefix_operation") == "reuse"]
        if creates or reads:
            result[kind]["ark_prefix"] = {
                "creation_requests": len(creates),
                "successful_creations": sum(c.get("ok") is True for c in creates),
                "creation_input_tokens": sum((c.get("usage") or {}).get("input_tokens", 0) for c in creates),
                "reuse_requests": len(reads),
                **cache_metrics(reads),
            }
    return result


def model_usage(records, prices):
    if prices:
        if not prices.get("currency") or not prices.get("as_of") or not isinstance(prices.get("models"), dict):
            raise ValueError("price table needs currency, as_of and models")
        for price in prices["models"].values():
            for value in price.values():
                if value is not None and (isinstance(value,bool) or not isinstance(value,(int,float)) or not math.isfinite(value) or value<0):
                    raise ValueError("prices must be nonnegative numbers or null")
    calls = [c for r in records for c in r.get("calls", [])]
    totals = {k: 0 for k in ("input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens")}
    known, cost, priced = 0, 0.0, 0
    for c in calls:
        u = c.get("usage")
        if not isinstance(u, dict):
            continue
        known += 1
        for k in totals:
            totals[k] += u.get(k, 0)
        price = prices.get("models", {}).get(c["model"])
        if price and all(price.get(k) is not None for k in totals):
            cost += sum(u.get(k, 0)*price[k]/1_000_000 for k in totals)
            priced += 1
    business = [c for c in calls if c.get("ark_prefix_operation") != "create"]
    business_cache = cache_metrics(business)
    return {"requests": len(calls), "usage_known": known, "usage_unknown": len(calls)-known, **totals,
            "business_request_cache_hit": business_cache["hit"],
            "business_request_usage_unknown": business_cache["usage_unknown"],
            "business_request_confirmed_hit_fraction": rate(business_cache["hit"]["passed"], len(business)),
            "ark_prefix_creation_requests":sum(c.get("ark_prefix_operation") == "create" for c in calls),
            "requests_by_model": {name:sum(c["model"]==name for c in calls) for name in sorted({c["model"] for c in calls})},
            "provider_reported_cache_hit":rate(sum((c.get("usage") or {}).get("cache_read_input_tokens",0)>0 for c in calls),known),
            "priced_requests": priced, "known_cost": cost if priced else None,
            "complete_cost": cost if calls and priced == len(calls) and not any(c.get("ark_prefix_operation") for c in calls) else None,
            "currency": prices.get("currency"), "price_as_of": prices.get("as_of"),
            "excludes": "embedding usage/cost, Ark cache storage and any unknown provider usage"}


def report(out, reviews=None, baseline=None, online=None, prices_path=None):
    manifest = read_json(out / "manifest.json")
    cases = read_json(out / "cases.json")
    by_id = {c["id"]: c for c in cases}
    records = rows(out / "live.jsonl")
    human = review_map(out / "reviews-applied.jsonl")
    if reviews:
        human.update(review_map(reviews))
    grades, pending, badcases = [], [], []
    seen = set()
    for r in records:
        key = (r["case_id"], r["repeat"])
        if key in seen or key[0] not in by_id or r.get("mode") != "live":
            raise ValueError("duplicate, unknown or non-live run in live results")
        seen.add(key)
        c = by_id[key[0]]
        g = {"case_id": key[0], "repeat": key[1], "kind": c["kind"], "slice": c["slice"], **grade(c, r)}
        digest = fingerprint(r)
        h = human.get(key)
        if h and h.get("trace_sha256") != digest:
            raise ValueError("review trace hash mismatch")
        g["human_verdict"] = h["verdict"] if h else ("not_required" if c["kind"] == "memory" else "pending")
        g["passed"] = g["deterministic_pass"] and g["human_verdict"] in {"pass", "not_required"}
        grades.append(g)
        if g["human_verdict"] == "pending":
            pending.append({"case_id":key[0],"repeat":key[1],"trace_sha256":digest,"verdict":"pending","reviewer":"","evidence":"","rubric":c["rubric"]})
        if not g["deterministic_pass"] or g["human_verdict"] == "fail":
            badcases.append({"case_id":key[0],"repeat":key[1],"source":{"type":"historical_badcase","reference":str(out/"live.jsonl"),"trace_sha256":digest},"failed_checks":[k for k,v in g["checks"].items() if not v],"human_verdict":g["human_verdict"],"promotion":"review and minimize before adding to dataset"})
    if set(human)-seen:
        raise ValueError("review refers to a run absent from this report")
    (out / "reviews-applied.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False)+"\n" for r in human.values()), encoding="utf-8")
    expected = manifest.get("expected_live_runs", 0)
    rule = read_json(out/"rules-summary.json") if (out/"rules-summary.json").exists() else {"gate":"not_measured"}
    prices = read_json(prices_path) if prices_path else {}
    groups = {}
    for category in sorted({g["slice"] for g in grades}):
        gs = [g for g in grades if g["slice"] == category]
        groups[category] = {"deterministic":rate(sum(g["deterministic_pass"] for g in gs),len(gs)),
                            "fully_reviewed_pass":rate(sum(g["passed"] for g in gs),len(gs)),
                            "pending":sum(g["human_verdict"] == "pending" for g in gs)}
    gate = "NOT_READY"
    if rule["gate"] == "fail" or any(not g["deterministic_pass"] or g["human_verdict"] == "fail" for g in grades):
        gate = "BLOCKED"
    elif rule["gate"] == "pass" and expected and len(records) == expected and not pending and all(g["passed"] for g in grades):
        gate = "PASS_EVALUATED_SCOPE"
    memory = [r for r in records if r["kind"] == "memory"]
    semantic = [r for r in memory if r.get("retrieval_mode") == "semantic" and r.get("error") is None]
    recall = [len(set(r.get("retrieved", [])) & set(by_id[r["case_id"]]["relevant_ids"]))/len(set(by_id[r["case_id"]]["relevant_ids"])) for r in semantic]
    summary = {"gate":gate,"rules":rule,"expected_live_runs":expected,"observed_live_runs":len(records),"pending_reviews":len(pending),
               "slices":groups,"runs":grades,"usage":model_usage(records,prices),
               "cache_by_kind":cache_by_kind(records),
               "latency":{kind:{"completed_ms":percentiles([r.get("elapsed_ms") for r in records if r["kind"]==kind and not r.get("error")]),
                                 "failed_runs":sum(bool(r.get("error")) for r in records if r["kind"]==kind)} for kind in KINDS},
               "server_first_text_ms":percentiles([r.get("first_text_ms") for r in records if r["kind"]=="npc"]),
               "npc_runs_without_text":sum(r.get("first_text_ms") is None for r in records if r["kind"]=="npc"),
               "memory":{"queries":len(memory),"semantic_queries":len(semantic),"recall_at_3":sum(recall)/len(recall) if recall else None,
                         "fallback_queries":sum(r.get("retrieval_mode")=="recent" for r in memory)},
               "online":online_metrics(online),
               "not_measured":["Godot client-visible latency", "player acceptance without real feedback", "automatic semantic quality without human review", "invitation-to-arrival live path", "embedding cost"]}
    summary["configuration_fingerprint"] = manifest["configuration_fingerprint"]
    summary["dataset_sha256"] = manifest["dataset_sha256"]
    for session in rows(online):
        if not session["success"] or session.get("accepted") is False:
            badcases.append({"session_id":session["session_id"],"source":{"type":"historical_badcase","reference":session["source_ref"]},
                             "task_type":session["task_type"],"success":session["success"],"accepted":session.get("accepted"),
                             "promotion":"inspect authorized production trace, redact and construct minimal independent fixture before regression"})
    summary["layers"] = {
        "tool": {key: rate(sum(g["checks"][key] for g in grades if key in g["checks"]), sum(key in g["checks"] for g in grades))
                 for key in ("allowed_tool_selection", "required_tools", "tool_parameter_schema", "tool_execution")},
        "trajectory": {key: rate(sum(g["checks"][key] for g in grades if key in g["checks"]), sum(key in g["checks"] for g in grades))
                       for key in ("prerequisite", "no_duplicate_tool_result", "action_allowed_at_stage", "committed_decisions", "acceptance_validated", "budget", "direct_acceptance_skips_director", "direct_bargain_skips_director", "autonomous_skips_director", "coordination_obtained_missing_condition", "coordination_target_outcome", "both_consents_required", "no_repeat_refused_carrier", "replanned_after_refusal", "change_revoked_old_offer", "replanned_after_change", "followup_target_outcome")},
        "end_to_end": {"scope": "arrived meeting to authorized repair or followup transport or justified stop",
                       "reviewed_pass": rate(sum(g["passed"] for g in grades if g["kind"] in {"negotiation", "followup"}), sum(g["kind"] in {"negotiation", "followup"} for g in grades))},
        "online": summary["online"]}
    first_decisions = []
    for r in records:
        event_ids = set()
        for call in r.get("calls", []):
            if "decision_valid" in call and call.get("event_id") not in event_ids:
                event_ids.add(call.get("event_id"));first_decisions.append(call["decision_valid"])
    summary["layers"]["trajectory"]["first_attempt_structured_decision"] = rate(sum(first_decisions),len(first_decisions))
    if baseline:
        old = read_json(baseline)
        compatible = old.get("dataset_sha256") == summary["dataset_sha256"]
        summary["baseline"] = {"same_dataset":compatible,"same_configuration":old.get("configuration_fingerprint")==summary["configuration_fingerprint"],
                               "slices":{k:{"current":v["fully_reviewed_pass"],"baseline":old.get("slices",{}).get(k,{}).get("fully_reviewed_pass")} for k,v in groups.items()}} if compatible else {"comparable":False,"reason":"dataset changed; no percentage improvement computed"}
    write_json(out/"summary.json",summary)
    pending.sort(key=lambda r: fingerprint([r["case_id"],r["repeat"]]))
    for filename, rs in (("review-queue.jsonl",pending),("badcases.jsonl",badcases)):
        (out/filename).write_text("".join(json.dumps(r,ensure_ascii=False)+"\n" for r in rs),encoding="utf-8")
    text = ["# Agent 能力评测报告", "", f"门禁：**{gate}**", "", f"规则检查：{rule.get('passed',0)}/{rule.get('total',0)}；真实模型运行：{len(records)}/{expected}；待人工复核：{len(pending)}。", "",
            "工具与轨迹以实际请求、执行结果和必要前置条件判定，不要求唯一动作顺序。确定性通过不等于语义质量通过。", "",
            "| 场景切片 | 确定性通过 | 完整复核通过 | 待复核 |", "|---|---:|---:|---:|"]
    for k,v in groups.items():
        a,b=v["deterministic"],v["fully_reviewed_pass"]
        text.append(f"| {k} | {a['passed']}/{a['total']} | {b['passed']}/{b['total']} | {v['pending']} |")
    text += ["", "## 分层指标、延迟、调用与记忆", "", "```json", json.dumps({k:summary[k] for k in ('layers','latency','server_first_text_ms','npc_runs_without_text','usage','cache_by_kind','memory','online')},ensure_ascii=False,indent=2), "```", "",
             "## 口径与证据", "", "- 规则测试使用固定输入，不是线上成功率；样本比例附 Wilson 95% 区间，重复运行不等于独立业务场景。",
             "- 现场协商从双方到场后开始；不宣称覆盖真实玩家邀请、走路或 Godot 渲染。NPC 对话指标来自生产 Agent 与真实工具，但不含 HTTP/客户端耗时。",
             "- 合理停止可通过；是否有依据需人工查看问题、回答和公开来源。服务失败不计作合理停止。",
             "- Unknown usage 不记为零。费用仅按提供的模型价格表计算；embedding 成本未纳入。",
             "- 首段文本为服务端回调计时；失败、无文本及语义检索回退单列。",
             "- 线上统计只接受用户提供的真实生产会话导出；没有数据就是未测。",
             "- review-queue.jsonl 用于人工校准；badcases.jsonl 保存待归档失败样本；live.jsonl 含独立测试世界的可追溯决策与结果。",
             "- 此门禁仅适用于所选数据集范围，不是整个产品的上线批准。"]
    (out/"report.md").write_text("\n".join(text)+"\n",encoding="utf-8")
    print(f"Report: {out/'report.md'}\nGate: {gate}")
    return summary


def max_tokens_env(name):
    raw = os.getenv(name, "").strip()
    if not raw:
        return 1024
    try:
        val = int(raw)
    except ValueError as err:
        raise ValueError(f"{name} must be an integer between 256 and 16384") from err
    if val < 256 or val > 16384:
        raise ValueError(f"{name} must be between 256 and 16384")
    return val


def director_max_tokens():
    return max_tokens_env("DIRECTOR_MAX_TOKENS")


def discussion_max_tokens():
    return max_tokens_env("DISCUSSION_MAX_TOKENS")


def main(argv=None):
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--mode",choices=["offline","live","report"],default="offline")
    p.add_argument("--output",type=Path)
    p.add_argument("--dataset",type=Path,default=DEFAULT_DATA)
    p.add_argument("--split",choices=["dev","holdout","all"],default="dev")
    p.add_argument("--kind", action="append", choices=sorted(KINDS), help="select one or more kinds (repeat the option)")
    p.add_argument("--case")
    p.add_argument("--repeats",type=int,default=1)
    p.add_argument("--max-requests",type=int,default=100)
    p.add_argument("--baseline",type=Path)
    p.add_argument("--reviews",type=Path)
    p.add_argument("--online",type=Path)
    p.add_argument("--prices",type=Path)
    a=p.parse_args(argv)
    if a.repeats<1 or a.max_requests<1:
        p.error("positive repeats and max-requests required")
    if a.mode=="report":
        if not a.output: p.error("--output existing evaluation directory required")
        result=report(a.output,a.reviews,a.baseline,a.online,a.prices)
        return 1 if result["gate"]=="BLOCKED" else (0 if result["gate"]=="PASS_EVALUATED_SCOPE" else 3)
    data=read_json(a.dataset);validate_cases(data)
    selected=[c for c in data if (a.split=="all" or c["split"]==a.split) and (not a.kind or c["kind"] in a.kind) and (not a.case or c["id"]==a.case)]
    if not selected:p.error("no selected cases (check --split)")
    if a.mode=="live" and any(c["kind"]!="memory" for c in selected) and not os.getenv("API_KEY"):
        p.error("live mode requires API_KEY in environment; never put it in dataset")
    out=(a.output or ROOT/"eval-results"/datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%S.%fZ")).resolve()
    out.mkdir(parents=True,exist_ok=False)
    cfg={k:v for k,v in os.environ.items() if k in {"MODEL","FALLBACK_MODEL","NPC_CHAT_MODEL","NPC_CHAT_FALLBACK_MODEL","NPC_DISCUSSION_MODEL","NPC_DISCUSSION_FALLBACK_MODEL","TRANSPORT_CARRIER_MODEL","TRANSPORT_DIRECTOR_MODEL","DIRECTOR_MODEL","DIRECTOR_FALLBACK_MODEL","MODEL_ATTEMPT_TIMEOUT","EMBEDDING_MODEL","GAME_MEMORY_VECTOR_ENABLED"}}
    # Endpoint identity participates in comparison without exposing URLs/tokens.
    for key in ("ARK_REPAIR_PREFIX_MODEL", "ARK_TRANSPORT_DIRECTOR_PREFIX_MODEL", "ARK_TRANSPORT_PAYER_PREFIX_MODEL", "NPC_LIGHT_MODEL", "NPC_LIGHT_DISABLE_THINKING"):
        if os.getenv(key, "").strip():
            cfg[key] = os.environ[key].strip()
    cfg["endpoint_sha256"]=fingerprint({k:os.getenv(k,"") for k in ("BASE_URL","EMBEDDING_BASE_URL")})
    if os.getenv("ARK_REPAIR_RESPONSES_URL", "").strip():
        cfg["ark_repair_responses_endpoint_sha256"] = fingerprint(os.environ["ARK_REPAIR_RESPONSES_URL"].strip())
    for key in ("ARK_SESSION_AFFINITY", "PROMPT_CACHE_CONTROL", "STRUCTURED_TOOL_CHOICE", "STRUCTURED_OUTPUT_SCHEMA", "DISABLE_THINKING", "NPC_CHAT_DISABLE_THINKING", "NPC_DISCUSSION_DISABLE_THINKING", "DIRECTOR_DISABLE_THINKING", "TRANSPORT_CARRIER_DISABLE_THINKING", "TRANSPORT_DIRECTOR_DISABLE_THINKING"):
        cfg[key] = os.getenv(key, "").strip().lower()
    cfg["director_max_tokens"] = director_max_tokens()
    cfg["discussion_max_tokens"] = discussion_max_tokens()
    cfg["repeats"]=a.repeats;cfg["max_requests"]=a.max_requests
    git=subprocess.run(["git","rev-parse","HEAD"],cwd=ROOT,capture_output=True,text=True)
    diff=subprocess.run(["git","diff","--binary","HEAD"],cwd=ROOT,capture_output=True)
    manifest={"created_at":datetime.now(timezone.utc).isoformat(),"mode":a.mode,"git_commit":git.stdout.strip(),"tracked_diff_sha256":hashlib.sha256(diff.stdout).hexdigest(),
              "dataset_sha256":fingerprint(selected),"configuration":cfg,"configuration_fingerprint":fingerprint(cfg),"expected_live_runs":len(selected)*a.repeats if a.mode=="live" else 0}
    source_files = [f for base in ("internal", "cmd", "scripts", "eval", "config") for f in (ROOT/base).rglob("*")
                    if f.is_file() and f.suffix in {".go", ".py", ".ps1", ".json", ".sql"} and not any(part.startswith('.') for part in f.relative_to(ROOT).parts[:-1]) and "__pycache__" not in f.parts]
    manifest["source_sha256"] = fingerprint({f.relative_to(ROOT).as_posix():hashlib.sha256(f.read_bytes()).hexdigest() for f in source_files})
    write_json(out/"manifest.json",manifest);write_json(out/"cases.json",selected)
    rule=rules(out)
    if a.mode=="live" and rule["gate"]=="pass":
        executable=out/("agent-eval.exe" if os.name=="nt" else "agent-eval")
        code=invocation(["go","build","-o",str(executable),"./cmd/agent-eval"],out/"build.log")
        if code==0:
            code=invocation([str(executable),"-cases",str(out/"cases.json"),"-output",str(out/"live.jsonl"),"-repeats",str(a.repeats),"-max-requests",str(a.max_requests)],out/"live.log",timeout=max(600,len(selected)*a.repeats*490))
        manifest["live_exit_code"]=code;write_json(out/"manifest.json",manifest)
    result=report(out,a.reviews,a.baseline,a.online,a.prices)
    if rule["gate"]!="pass" or result["gate"]=="BLOCKED":return 1
    if a.mode=="live" and result["gate"]!="PASS_EVALUATED_SCOPE":return 3
    return 0


if __name__=="__main__":
    try:
        sys.exit(main())
    except (ValueError,OSError,KeyError) as e:
        print(f"Evaluation error: {e}",file=sys.stderr)
        sys.exit(2)
