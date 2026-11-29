"""可配置的图形与推理题；保留作品，不把生成成功当成质量评分。"""
from __future__ import annotations

import re
import uuid
from .protocol import MessagesClient
from .freshness import model_matches

DEFAULT_PROMPT = "做一张精细的SVG动画，内容是鹈鹕骑着自行车在孙悟空开的大型飞机机翼上骑行，鹈鹕展开翅膀，上面托着秦始皇的北极熊，秦始皇骑在熊上打螺丝。鹈鹕喊出\n“在一个黑色的袋子里放有三种口味的糖果，每种糖果有两种不同的形状（圆形和五角星形，不同的形状靠手感可以分辨）。现已知不同口味的糖和不同形状的数量统计如下表。参赛者需要在活动前决定摸出的糖果数目，那么，最少取出多少个糖果才能保证手中同时拥有不同形状的苹果味和桃子味的糖？（同时手中有圆形苹果味匹配五角星桃子味糖果，或者有圆形桃子味匹配五角星苹果味糖果都满足要求）\n苹果味 桃子味 西瓜味\n圆形 7 9 8\n五角星形 7 6 4” 的结果数值。\n你不需要任何测试。只输出 SVG 源码，不要 Markdown 代码围栏或说明，不使用外部资源。"
DEFAULT_QUESTIONS = [{"title": "SVG综合推理题", "prompt": DEFAULT_PROMPT}]
EFFORTS = ("max", "high", "medium", "low", "none")


def validate_questions(questions):
    if not isinstance(questions, list) or not 1 <= len(questions) <= 4:
        raise ValueError("智商检测需配置1至4道题")
    for question in questions:
        if not isinstance(question, dict) or set(question) - {"title", "prompt"}:
            raise ValueError("题目格式无效")
        if not isinstance(question.get("title"), str) or not 1 <= len(question["title"].strip()) <= 80:
            raise ValueError("题目名称需为1至80字")
        if not isinstance(question.get("prompt"), str) or not 1 <= len(question["prompt"].strip()) <= 12000:
            raise ValueError("每道提示词需为1至12000字")
    return questions


def output_format(text):
    content = text.strip()
    fenced = re.fullmatch(r"```(?:svg|html|xml)?\s*\n(.*?)\n```", content, re.S | re.I)
    if fenced:
        content = fenced.group(1).strip()
    probe = re.sub(r"^<\?xml.*?\?>\s*", "", content, flags=re.S)
    kind = "svg" if re.match(r"<svg(?=[\s/>])", probe, re.I) else "html" if re.match(r"(?:<!doctype\s+html|<(?:html|head|body|main|section|div|article|style|canvas|table|h[1-6]|p)(?=[\s/>]))", probe, re.I) else "text"
    return kind, content


def run_intelligence(context):
    options = context.options
    client = MessagesClient(context.client.url, context.client.key, options.iq_timeout, options.auth)
    client.response_limit = 64 * 1024 * 1024
    client.max_text_chars = 2 * 1024 * 1024
    cases = []
    for number, question in enumerate(options.iq_questions, 1):
        if context.stop_reason:
            break
        body = {"model": options.model, "stream": True, "max_tokens": options.iq_max_tokens,
                "messages": [{"role": "user", "content": question["prompt"]}]}
        if options.iq_effort != "none":
            body.update(thinking={"type": "adaptive"}, output_config={"effort": options.iq_effort})
        row = context.call("intelligence", number, body, str(uuid.uuid4()), client=client,
                           check_usage=False, details={"question_title": question["title"]})
        result = row["result"]
        kind, content = output_format(result.get("text", ""))
        state = "review" if result["success"] else "incomplete" if result.get("protocol_success") else "fail"
        if state == "review" and not model_matches(options.model, result.get("response_model")):
            state = "model_mismatch"
        row["intelligence"] = {"status": state, "format": kind, "title": question["title"],
                               "characters": len(content), "effort": options.iq_effort}
        cases.append({**row["intelligence"], "round": number, "evidence_id": result.get("evidence_id")})
        if state != "review":
            context.note("intelligence_incomplete", question["title"] + "：" + (result.get("error") or "输出不完整，结束原因=" + str(result.get("stop_reason"))), "incomplete", row=row)
    context.intelligence_summary = {"status": "review" if len(cases) == len(options.iq_questions) and all(c["status"] == "review" for c in cases) else "incomplete", "cases": cases}
