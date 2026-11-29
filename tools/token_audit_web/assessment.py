"""把各专项证据转换成可定位的结论，预期拒绝不等同传输失败。"""
from collections import Counter


def verdict(row, summary):
    result, name = row.get("result", {}), row.get("test")
    if result.get("evidence_error"):
        return "unknown", "原始证据保存失败：" + result["evidence_error"]
    if name == "signature":
        item = row.get("signature", {})
        outcome = item.get("outcome")
        if item.get("case") == "seed":
            return ("pass", "取得有效签名来源") if outcome == "source_valid" else ("unknown", "签名来源无效")
        if not item.get("controls_valid"):
            return "unknown", "原样对照无效，不能据此判断验签"
        reference = item.get("reference_comparison") or {}
        if reference.get("status") == "different":
            return "fail", "与可信签名参照不同"
        if reference.get("status") == "match":
            return "pass", "与可信签名参照一致"
        if item.get("core"):
            if outcome in ("rejected_http_400", "rejected_stream_error"):
                return "pass", "按预期明确拒绝变更签名"
            if outcome == "accepted":
                return "fail", "核心签名变更被完整接受"
            return "unknown", "未得到可判定的验签响应"
        if item.get("case", "").startswith("original"):
            return ("pass", "原样对照成功") if outcome == "accepted" else ("unknown", "原样对照失败")
        return "review", "兼容性或编码边界结果，需结合参照评阅"
    if name == "signature_freshness":
        model = row.get("freshness", {}).get("request_model")
        item = next((m for m in (summary.get("signature_freshness") or {}).get("models", []) if m["model"] == model), {})
        state = item.get("status", "unknown")
        return state, {"pass": "时间窗口及跨轮递增符合要求", "fail": "时间窗口、跨轮递增或AWSB条件不符合要求"}.get(state, "缺少足够有效签名证据")
    if name == "signature_relay":
        item = row.get("relay", {})
        if item.get("case") == "seed":
            return ("pass", "来源有效") if item.get("outcome") == "source_valid" else ("unknown", "来源无效")
        if not item.get("controls_valid"):
            return "unknown", "原样续接对照无效"
        if item.get("case") == "changed_question":
            return ("fail", "修改原题仍被接受，原题绑定未得到确认") if item.get("outcome") == "accepted" else ("pass", "明确拒绝修改原题") if item.get("outcome") == "rejected_signature" else ("unknown", "无法确认原题绑定")
        return ("pass", "续接成功") if item.get("outcome") == "accepted" else ("unknown", "续接不兼容或无法判断")
    if name == "intelligence":
        state = row.get("intelligence", {}).get("status", "unknown")
        if state == "model_mismatch":
            return "unknown", "返回模型与请求模型不同，作品保留供评阅"
        return ("review", "输出已生成，作品质量待评阅") if state == "review" else ("unknown", "达到预算或输出不完整") if state == "incomplete" else ("fail", result.get("error") or "未取得作品")
    if not result.get("protocol_success"):
        return "fail", result.get("error") or "响应未完成协议收尾"
    if not result.get("success"):
        return "unknown", "正文未完整完成：" + str(result.get("stop_reason"))
    notes = row.get("observations", [])
    if any(n.get("level") == "warning" for n in notes):
        return "fail", "；".join(n["message"] for n in notes if n.get("level") == "warning")
    if any(n.get("level") == "incomplete" for n in notes):
        return "unknown", "；".join(n["message"] for n in notes if n.get("level") == "incomplete")
    return "pass", "已通过本项已执行的检查"


def annotate(summary):
    for row in summary.get("rows", []):
        state, reason = verdict(row, summary)
        row["assessment"] = {"status": state, "reason": reason}
    items = []
    for name in summary.get("tests", []):
        rows = [r for r in summary.get("rows", []) if r["test"] == name]
        counts = Counter(r["assessment"]["status"] for r in rows)
        skipped = next((s for s in summary.get("skipped_tests", []) if s["test"] == name), None)
        state = next((s for s in ("fail", "unknown", "review", "pass") if counts[s]), "skipped" if skipped else "unknown")
        reasons = []
        expected = summary.get("expected_requests", {}).get(name)
        notes = [n for n in summary.get("observations", []) if n.get("test") == name or n.get("code") in ("run_error", "interrupted")]
        if expected is not None and len(rows) != expected:
            reasons.append("已执行" + str(len(rows)) + "/" + str(expected) + "次，存在未完成检查")
            if state != "fail":
                state = "unknown"
        if any(n.get("level") == "incomplete" for n in notes):
            if state != "fail":
                state = "unknown"
        for note in notes:
            reasons.append(note["message"])
        if name == "signature_freshness":
            overall = (summary.get(name) or {}).get("status", "unknown")
            if overall != "pass" and state != "fail":
                state = overall
            for model in (summary.get(name) or {}).get("models", []):
                if model["status"] != "pass":
                    reasons.append(model["model"] + "：" + {"fail": "未通过现签条件", "skipped": "目录缺少该模型", "unknown": "签名证据不足"}.get(model["status"], "无法确认"))
        if any(n.get("level") == "warning" for n in notes) and state == "pass":
            state = "review"
        if skipped and state != "fail":
            state = "skipped"
            reasons.append(skipped["reason"])
        items.append({"test": name, "status": state, "counts": dict(counts), "requests": len(rows),
                      "reason": "；".join(dict.fromkeys(reasons)), "evidence_ids": [r["result"].get("evidence_id") for r in rows if r["assessment"]["status"] != "pass"]})
    summary["assessments"] = items
