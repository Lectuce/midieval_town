#!/usr/bin/env bash
set -euo pipefail

echo "=== 1/4 SSE 流式推送与故障注入评测 (300 轮) ==="
go test -v -count=1 -run TestSSEStreamFaultInjectionEval ./internal/handler

echo ""
echo "=== 2/4 长期记忆规模检索与降级评测 (1200 轮对话 / 2400 条记忆 / 300 次查询) ==="
go test -v -count=1 -run TestMemoryScaleDegradationAndOutboxEval ./internal/game/memory

echo ""
echo "=== 3/4 单机前后台竞态与崩溃恢复评测 (165 组场景) ==="
go test -v -count=1 -run TestSinglePlayerRaceAndCrashRecoveryEval ./internal/game/negotiation

echo ""
echo "=== 4/4 前端 Web SSE 协议边界测试 (16 项) ==="
node --test frontend/verification/web_dialogue_stream.test.cjs
