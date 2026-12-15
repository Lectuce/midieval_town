#!/usr/bin/env bash
# Run from the repository root with the same two credentials as the explicit-cache baseline.
set -eu
: "${API_KEY:?load the Agent Plan key}" "${BASE_URL:?load the Agent Plan URL}"
: "${ARK_RESPONSES_API_KEY:?load the metered Responses key used for the successful repair run}"
export ARK_REPAIR_RESPONSES_URL="${ARK_REPAIR_RESPONSES_URL:-https://ark.cn-beijing.volces.com/api/v3/responses}"
export MODEL=doubao-seed-2.0-mini
export DIRECTOR_MODEL="$MODEL" NPC_CHAT_MODEL="$MODEL" NPC_DISCUSSION_MODEL="$MODEL"
export ARK_REPAIR_PREFIX_MODEL=doubao-seed-2-0-mini-260428
export ARK_TRANSPORT_PAYER_PREFIX_MODEL="$ARK_REPAIR_PREFIX_MODEL"
export ARK_TRANSPORT_DIRECTOR_PREFIX_MODEL="$ARK_REPAIR_PREFIX_MODEL"
export TRANSPORT_CARRIER_MODEL=deepseek-v4-1-flash-261017
export TRANSPORT_DIRECTOR_MODEL="$TRANSPORT_CARRIER_MODEL" NPC_LIGHT_MODEL="$TRANSPORT_CARRIER_MODEL"
export DISABLE_THINKING=false NPC_CHAT_DISABLE_THINKING=false NPC_DISCUSSION_DISABLE_THINKING=false DIRECTOR_DISABLE_THINKING=false
export TRANSPORT_CARRIER_DISABLE_THINKING=true TRANSPORT_DIRECTOR_DISABLE_THINKING=true NPC_LIGHT_DISABLE_THINKING=true
export DIRECTOR_MAX_TOKENS=1024 DISCUSSION_MAX_TOKENS=1024 MODEL_ATTEMPT_TIMEOUT=14s
export ARK_SESSION_AFFINITY=false PROMPT_CACHE_CONTROL=false STRUCTURED_TOOL_CHOICE=false STRUCTURED_OUTPUT_SCHEMA=false
unset FALLBACK_MODEL NPC_CHAT_FALLBACK_MODEL NPC_DISCUSSION_FALLBACK_MODEL DIRECTOR_FALLBACK_MODEL

run="eval-results/cache-target-140-$(date -u +%Y%m%dT%H%M%SZ)"
echo "结果目录 $run"
rc=0
python3 scripts/evaluate_agent.py --mode live --split all --kind npc --kind negotiation --kind followup \
  --repeats 5 --max-requests 640 --output "$run" || rc=$?
if [[ -f "$run/summary.json" ]]; then
  metric_rc=0
  python3 - "$run/summary.json" <<'PY' || metric_rc=$?
import json, sys
with open(sys.argv[1], encoding="utf-8") as f:
    summary = json.load(f)
usage = summary["usage"]
print(f'完成 {summary["observed_live_runs"]}/{summary["expected_live_runs"]}，门禁 {summary["gate"]}')
for label, key in [("已知用量命中率", "business_request_cache_hit"), ("全部业务请求的已确认命中占比", "business_request_confirmed_hit_fraction")]:
    hit = usage[key]
    fraction = "无样本" if hit["rate"] is None else format(hit["rate"], ".1%")
    print(f'{label} {hit["passed"]}/{hit["total"]} = {fraction}')
print(f'业务用量未知 {usage["business_request_usage_unknown"]}，前缀创建请求 {usage["ark_prefix_creation_requests"]}')
all_requests = usage["business_request_confirmed_hit_fraction"]
complete = summary["observed_live_runs"] == summary["expected_live_runs"] == 140
reached = complete and all_requests["total"] > 0 and 5 * all_requests["passed"] >= 4 * all_requests["total"]
print("140 场全局缓存目标：" + ("达到 80%" if reached else "尚未证实达到 80%"))
sys.exit(0 if reached else 1)
PY
  if [[ "$rc" == 0 ]]; then rc=$metric_rc; fi
fi
exit "$rc"
