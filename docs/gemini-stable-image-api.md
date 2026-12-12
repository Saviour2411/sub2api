# Gemini 稳定通道生图接口

核验日期：2026-12-10，北京时间。

适用对象：使用本站 API Key、绑定 **Gemini-稳定通道**，通过 HTTP 或 Gemini SDK 生成、编辑图片的用户。

## 1. 接入摘要

- 接口根地址：`https://direct.saviour.cc.cd`，不是 Google 官方地址。
- 使用本站 API Key，且 Key 必须绑定 **Gemini-稳定通道**。不需要 Google Key，也不在请求中传 `group_id`。
- 非流式：`POST /v1beta/models/{model}:generateContent`。
- 流式：`POST /v1beta/models/{model}:streamGenerateContent?alt=sse`。
- 本分组不支持 OpenAI Images 的 `/v1/images/generations`、`/v1/images/edits`。本站虽有 Chat Completions/Responses 兼容入口，但不能据此认为 Gemini 生图专用字段在这些入口同样有效。
- 初次接入可用 `gemini-nano-banana-3`，先以 `1K` 或 `2K`、单张图片跑通，再启用高分辨率、搜索、遮罩等选项。

**核验边界：**已只读核对服务器 1 的活动版本、分组、可调度账号模型映射，以及最近 24 小时聚合生图用量。下列四个系列均有已入库的实际出图记录，但不等于每种参数组合都已验证。本次没有新增生图请求、没有收费探测；高级参数以“官方定义 + 本项目原生转发路径”确认，仍受实际兼容上游实现、额度和调度状态影响。

## 2. 模型名称

使用表中的“本站调用名”，不要自行删除或添加 `preview`。

| 模型系列 | 本站建议调用名 | 已配置的其他调用名 | 官方分辨率范围 |
| --- | --- | --- | --- |
| Nano Banana 3 | `gemini-nano-banana-3` | `nano-banana-3` | `1K`、`2K`、`4K`、`8K` |
| Nano Banana 2.1 | `gemini-nano-banana-2.1` | `nano-banana-2.1` | `1K`、`2K`、`4K` |
| Nano Banana 2 / Gemini 3.1 Flash Image | `gemini-3.1-flash-image` | `gemini-3.1-flash-image-preview`、`nano-banana-2` | `512`、`1K`、`2K`、`4K` |
| Nano Banana Pro / Gemini 3 Pro Image | `gemini-3-pro-image-preview` | `nano-banana-pro` | `1K`、`2K`、`4K` |

- 当前 Banana 2 上述调用名转发到 `gemini-3.1-flash-image-preview`；Pro 上游目标可能为 `gemini-3-pro-image-preview` 或 `nano-banana-pro`。
- Banana 3、2.1 部分名称也映射到供应商别名。别名代表路由配置，不是对底层版本、全部功能或相同价格的保证。
- `gemini-2.5-flash-image`、`gemini-3.1-flash-lite-image`、`gemini-3-pro-image` 不在本次核验的可调度生图映射中。旧界面、官方文档或默认目录出现的名字不等于本分组可用。
- `GET /v1beta/models` 或 `GET /v1/models` 可查询 Key 对应的目录。目录是模型声明，不是实时健康或参数能力探测。
- 以上为核验时快照，模型和分组配置可能调整。

```bash
# 以下 shell 示例适用于 Bash、WSL 或 Git Bash。
export SUB2API_BASE_URL='https://direct.saviour.cc.cd'
export SUB2API_API_KEY='替换为本站绑定 Gemini-稳定通道 的 API Key'

curl --silent --show-error --fail-with-body \
  "$SUB2API_BASE_URL/v1beta/models" \
  -H "x-goog-api-key: $SUB2API_API_KEY"
```

## 3. 认证与协议

| 项目 | 内容 |
| --- | --- |
| 推荐认证头 | `x-goog-api-key: <本站 API Key>` |
| 兼容认证头 | `Authorization: Bearer <本站 API Key>` |
| 请求类型 | `Content-Type: application/json`，UTF-8 |
| 非流式响应 | Gemini JSON，图片一般位于 `candidates[].content.parts[].inlineData` |
| 流式响应 | SSE，事件数据仍是 Gemini JSON，不是 OpenAI 的 `choices[].delta` |

认证头选一种即可。原生入口还兼容 `x-api-key` 和 `?key=`，但不建议把密钥放入 URL，以免进入日志或浏览器历史。

模型放在 URL 中；原生请求体不使用 OpenAI 的 `model`、`messages`、`prompt`、`n`、`size`、`response_format` 等顶层结构。

## 4. 参数说明

### 4.1 常用字段

以下使用 **REST JSON 的 camelCase 名称**。Python SDK 通常使用对应 snake_case；不要把 SDK 的 `config`、`image_config` 原样当成 REST 请求体。

| 字段 | 类型 | 必需 | 用法及边界 |
| --- | --- | --- | --- |
| `contents` | 数组 | 是 | 对话内容，首次通常只有一个用户内容对象 |
| `contents[].role` | 字符串 | 建议 | 用户为 `user`，历史模型回复为 `model`，不是 `assistant` |
| `contents[].parts` | 数组 | 是 | 文本、参考图都放这里，不能是空数组 |
| `contents[].parts[].text` | 字符串 | 普通生图需要 | 生图或编辑描述，支持中文；纯放大任务不传文本 |
| `contents[].parts[].inlineData.mimeType` | 字符串 | 参考图需要 | 建议 `image/png`、`image/jpeg`、`image/webp`，匹配真实文件 |
| `contents[].parts[].inlineData.data` | 字符串 | 参考图需要 | 标准 Base64，不带 `data:image/...;base64,` 前缀 |
| `generationConfig` | 对象 | 否 | 输出模态、图片规格、思考配置的容器 |
| `generationConfig.responseModalities` | 字符串数组 | 建议 | `["TEXT","IMAGE"]` 为文字与图片；`["IMAGE"]` 为只请求图片 |
| `generationConfig.imageConfig.aspectRatio` | 字符串 | 否 | 图片比例，见下节，不是像素尺寸 |
| `generationConfig.imageConfig.imageSize` | 字符串 | 否 | 使用模型支持的 `512`、`1K`、`2K`、`4K`、`8K`；`512` 也是字符串 |
| `generationConfig.thinkingConfig.thinkingLevel` | 字符串 | 否 | 模型允许的思考枚举，见 4.3 |
| `generationConfig.thinkingConfig.includeThoughts` | 布尔值 | 否 | 是否返回可见摘要；通常省略或 `false`，不是关闭思考 |
| `systemInstruction.parts[].text` | 字符串 | 否 | 通用系统要求；具体画面和编辑要求建议写在用户内容中 |
| `tools[].googleSearch` | 对象 | 否 | 搜索辅助，见第 9 节；由模型决定是否调用，可能增加费用 |
| `safetySettings` | 数组 | 否 | 原生安全阈值，受模型及上游权限限制，不保证关闭全部过滤 |

### 4.2 比例与分辨率

四个系列通用比例：

```text
1:1  2:3  3:2  3:4  4:3  4:5  5:4  9:16  16:9  21:9
```

Banana 3、2.1、2 额外支持：

```text
1:4  4:1  1:8  8:1
```

- `K` 必须大写，例如 `2K`，不是 `2k`、`2048` 或 `2048x2048`。
- 默认分辨率为 `1K`；未指定比例时通常依据参考图，无参考图时通常为 `1:1`。需要固定构图时显式指定。
- 档位不表示任意比例下长边都固定为该值，实际宽高以解码图片为准。
- 例如 Banana 3 的 `1:1 + 2K` 为 `2048x2048`，`16:9 + 8K` 官方规格为 `10880x6120`，不是固定 UHD 尺寸。
- 多张参考图放在同一 `parts` 中。官方总上限为 14 张，但人物/物体一致性另有限制，不保证 14 个主体完全一致。
- 高分辨率会增大 Base64 和响应体。初次联调用少量参考图、`1K/2K`；请求大小上限取本站入口和实际上游的较小值。

### 4.3 思考配置

| 模型系列 | `thinkingLevel` | 官方默认值 |
| --- | --- | --- |
| Banana 3 | `MINIMAL`、`MEDIUM`、`HIGH` | `MEDIUM` |
| Banana 2.1 | `MINIMAL`、`MEDIUM`、`HIGH` | `MEDIUM` |
| Banana 2 | `MINIMAL`、`HIGH` | `MINIMAL` |
| Banana Pro | 建议省略，使用模型默认行为 | 不沿用上面三个系列的枚举承诺 |

`MINIMAL` 不代表关闭思考；`includeThoughts: false` 不代表不产生思考 token 或不计费。不要套用文本模型的 `thinkingBudget: 0`。

### 4.4 不应混用的字段

| 参数或做法 | 说明 |
| --- | --- |
| `generationConfig.maxOutputTokens` | 当前 Google 生图指南要求省略：Nano Banana 生图不支持用它限制图片或计费 token，可能造成不完整或失败 |
| 顶层 `size`、`quality`、`style`、`background`、`output_format` | OpenAI Images 参数；背景仅 Banana 3 用 `generationConfig.imageConfig.background` |
| `n`、`num_images`、把 `candidateCount` 当图片张数 | 不提供确定张数的同等承诺；提示词要求多图也不保证精确数量，独立批量任务分别提交并控制并发 |
| `negative_prompt`、`steps`、`sampler`、`cfg_scale`、`lora` | 不作为本协议支持参数，排除要求写入提示词 |
| `response_format: "b64_json"` | 图片本来就在 `inlineData.data` 中，不发送 OpenAI 响应格式参数 |
| `generationConfig.responseMimeType: "image/png"` | 不把文本 MIME 配置当图片格式开关，按返回 `inlineData.mimeType` 处理；透明 PNG 见 9.2 |
| `temperature`、`topP`、`topK`、`seed` 等通用字段 | 部分字段存在于通用 schema，但未逐模型验收，也不保证固定 seed 复现相同图片，初次接入省略 |
| 顶层 `stream: true` | 改用 `streamGenerateContent?alt=sse` 路径，不靠此字段切换流式 |

## 5. 文生图：curl

沿用第 2 节环境变量。此请求会产生真实用量，请使用自己的 Key 执行。

```bash
curl --silent --show-error --fail-with-body --max-time 600 \
  "$SUB2API_BASE_URL/v1beta/models/gemini-nano-banana-3:generateContent" \
  -H "x-goog-api-key: $SUB2API_API_KEY" \
  -H 'Content-Type: application/json' \
  --data-binary '{
    "contents": [{
      "role": "user",
      "parts": [{"text": "生成现代产品海报：银色无线耳机放在浅灰展台上，柔和侧光，真实产品摄影，右上角写中文标题：听见每一个细节。"}]
    }],
    "generationConfig": {
      "responseModalities": ["TEXT", "IMAGE"],
      "imageConfig": {"aspectRatio": "1:1", "imageSize": "2K"}
    }
  }' \
  --dump-header response-headers.txt \
  --output response.json
```

响应结构示意，以下占位字符串不是实际图片，字段也不保证每次全部出现：

```json
{
  "candidates": [{
    "content": {
      "role": "model",
      "parts": [
        {"text": "已生成图片。"},
        {
          "inlineData": {"mimeType": "image/jpeg", "data": "完整图片的Base64正文"},
          "thoughtSignature": "上游原始签名"
        }
      ]
    },
    "finishReason": "STOP"
  }],
  "usageMetadata": {}
}
```

处理规则：

1. 遍历 `candidates[].content.parts[]`，不能假定图片位于 `parts[0]`。
2. `thought: true` 属于思考过程，不直接作为最终交付图片。
3. 按 `inlineData.mimeType` 选择扩展名，不统一写成 `.png`。普通不透明图可能返回 JPEG，透明图返回 PNG，SVG 任务还可能返回 `image/svg+xml`。
4. HTTP 200 不等于出图成功：还要检查最终图片、`promptFeedback.blockReason`、`finishReason` 和 `error`。
5. `usageMetadata` 是用量，不是本站扣费金额；可能包括 `promptTokenCount`、`candidatesTokenCount`、`thoughtsTokenCount` 和模态明细。

## 6. Python：调用并保存图片

使用 Python 3 标准库，不依赖 SDK。环境变量与 curl 相同，可用 `SUB2API_IMAGE_MODEL` 覆盖模型。PowerShell 设置变量用 `$env:SUB2API_API_KEY='你的Key'`。

```python
import base64
import json
import os
from pathlib import Path
from urllib.error import HTTPError
from urllib.parse import quote
from urllib.request import Request, urlopen

BASE_URL = os.environ.get("SUB2API_BASE_URL", "https://direct.saviour.cc.cd").rstrip("/")
API_KEY = os.environ["SUB2API_API_KEY"]
MODEL = os.environ.get("SUB2API_IMAGE_MODEL", "gemini-nano-banana-3")


def generate(contents, generation_config):
    request = Request(
        f"{BASE_URL}/v1beta/models/{quote(MODEL, safe='')}:generateContent",
        data=json.dumps({
            "contents": contents, "generationConfig": generation_config,
        }, ensure_ascii=False).encode("utf-8"),
        headers={"x-goog-api-key": API_KEY, "Content-Type": "application/json"},
        method="POST",
    )
    try:
        with urlopen(request, timeout=600) as response:
            trace_id = response.headers.get("X-Client-Request-ID", "")
            result = json.load(response)
    except HTTPError as exc:
        detail = exc.read().decode("utf-8", errors="replace")
        raise RuntimeError(f"HTTP {exc.code}: {detail[:2000]}") from exc
    if "error" in result:
        raise RuntimeError(json.dumps(result["error"], ensure_ascii=False))
    print("请求跟踪ID：", trace_id)
    return result


def save_images(result, directory="gemini-output"):
    extensions = {
        "image/png": ".png", "image/jpeg": ".jpg",
        "image/webp": ".webp", "image/svg+xml": ".svg",
    }
    output = Path(directory)
    count = 0
    for candidate in result.get("candidates", []):
        for part in candidate.get("content", {}).get("parts", []):
            if part.get("thought"):
                continue
            if part.get("text"):
                print(part["text"])
            image = part.get("inlineData") or part.get("inline_data")
            if not image or not image.get("data"):
                continue
            mime = image.get("mimeType") or image.get("mime_type")
            if mime not in extensions:
                raise RuntimeError(f"未处理的图片格式：{mime}")
            content = base64.b64decode(image["data"], validate=True)
            if not content:
                continue
            output.mkdir(parents=True, exist_ok=True)
            count += 1
            path = output / f"image_{count:02d}{extensions[mime]}"
            # 独占创建，避免覆盖上次生成的文件。
            with path.open("xb") as file:
                file.write(content)
            print("图片文件：", path)
    if count == 0:
        reasons = [c.get("finishReason") for c in result.get("candidates", [])]
        raise RuntimeError(
            f"没有最终内联图片，finishReason={reasons}，"
            f"promptFeedback={result.get('promptFeedback')}"
        )
    print("用量：", json.dumps(result.get("usageMetadata", {}), ensure_ascii=False))
    return count


if __name__ == "__main__":
    response = generate(
        [{"role": "user", "parts": [{"text": "生成银色耳机产品海报，标题：听见每一个细节。"}]}],
        {
            "responseModalities": ["TEXT", "IMAGE"],
            "imageConfig": {"aspectRatio": "1:1", "imageSize": "2K"},
        },
    )
    save_images(response)
```

示例不自动重试。超时时上游可能已开始生成，立即重试可能重复生成并扣费。再次执行时为 `save_images` 指定新目录。生产应用还应限制响应大小、验证真实图片，并安全处理 SVG，不把未经处理的 SVG 直接插入网页。

### Google 官方 Python SDK

使用支持所需字段的 `google-genai` 版本。**`base_url` 填根地址，不追加 `/v1` 或 `/v1beta`**，版本单独指定：

```python
import os
from google import genai
from google.genai import types

client = genai.Client(
    api_key=os.environ["SUB2API_API_KEY"],
    http_options=types.HttpOptions(
        base_url="https://direct.saviour.cc.cd",
        api_version="v1beta",
        timeout=600_000,  # SDK 超时单位为毫秒。
    ),
)
response = client.models.generate_content(
    model="gemini-nano-banana-3",
    contents="生成银色耳机产品海报，标题：听见每一个细节。",
    config=types.GenerateContentConfig(
        response_modalities=["TEXT", "IMAGE"],
        image_config=types.ImageConfig(aspect_ratio="1:1", image_size="2K"),
    ),
)
```

SDK 字段落后于官方 REST 文档时可使用直接 HTTP。不要改用 `client.interactions.create`，本项目没有开放 Google Interactions 入口。

## 7. 图生图与多轮编辑

### 7.1 参考图

以下复用第 6 节的标准库 `generate`、`save_images`；文件必须是真实 PNG，不能只修改扩展名：

```python
reference = base64.b64encode(Path("reference.png").read_bytes()).decode("ascii")
contents = [{
    "role": "user",
    "parts": [
        {"text": "保留耳机外观和标志，把背景改成极简展台，添加柔和自然光。"},
        {"inlineData": {"mimeType": "image/png", "data": reference}},
    ],
}]
config = {
    "responseModalities": ["TEXT", "IMAGE"],
    "imageConfig": {"aspectRatio": "4:3", "imageSize": "2K"},
}
response = generate(contents, config)
save_images(response, "gemini-edited")
```

多参考图继续添加 `inlineData`，并说明“第一张用于主体、第二张用于配色”等用途。

不要把外部 URL 放入 `inlineData.data`。Google 的 `fileData`、Files API 与外部 URL 输入是另一条路径；本项目不会自动下载普通 URL 转成 Base64，也没有开放 Google `/upload/v1beta/files`。共享上游下文件还可能绑定具体账号；本指南以无需文件归属的 `inlineData` 为标准方式。

### 7.2 多轮修改

继续使用 7.1 的变量：

```python
# 保留完整回复，包含图片、文字、顺序和 thoughtSignature。
model_content = response["candidates"][0]["content"]
next_contents = contents + [
    model_content,
    {"role": "user", "parts": [{"text": "保持主体不变，把背景换成浅绿色。"}]},
]
next_response = generate(next_contents, config)
save_images(next_response, "gemini-edited-round-2")
```

- 保持模型和 Key 不变；历史角色用 `model`。
- 不只保存图片而丢掉其他 parts 或 `thoughtSignature`，不自行伪造签名。
- 展示结果可以跳过 `thought: true`，但下一轮历史保留完整 `content`，不使用展示过滤后的版本。
- 项目有会话粘性及换号签名兼容处理，但不保证跨模型、跨供应商、多轮长会话效果完全一致。

## 8. 流式生图

```bash
curl --no-buffer --silent --show-error --fail-with-body --max-time 600 \
  "$SUB2API_BASE_URL/v1beta/models/gemini-nano-banana-3:streamGenerateContent?alt=sse" \
  -H "x-goog-api-key: $SUB2API_API_KEY" \
  -H 'Content-Type: application/json' \
  --data-binary '{
    "contents": [{"role": "user", "parts": [{"text": "生成银色无线耳机产品海报。"}]}],
    "generationConfig": {
      "responseModalities": ["TEXT", "IMAGE"],
      "imageConfig": {"aspectRatio": "1:1", "imageSize": "2K"}
    }
  }'
```

客户端处理要求：

1. 按空行分隔事件，收集 `data:` 再解析 JSON，不把 TCP 数据块当成完整事件。
2. 忽略注释、心跳及空数据；兼容可能出现的 `[DONE]`，但不依赖它作为唯一结束标志。
3. 从各事件的 `candidates[].content.parts[]` 提取图片，常为较大的完整 Base64 part，不保证逐像素预览。
4. 忽略最终交付中的思考图片；兼容累计式重复事件，避免重复保存。不随意拼接两个完整 Base64 图片字符串。
5. 同时检查事件内 `error`、候选结束原因和连接完整性。HTTP 200 后仍可能失败，部分图片后断流也不能标记为完整成功。
6. 合并历史时保留全部语义和签名；初次实现多轮编辑建议先用非流式。

两种模式的参数位置相同。流式不代表免费、不保证更快出图，也不自动解决所有超时。

## 9. 可选高级能力

以下未在本次核验中新增收费实测。本站原生入口转发字段，但实际上游是否接受、返回质量和计费仍需小范围验收。**Banana 3 专属字段不要发送给 2.1、2、Pro。**

### 9.1 搜索辅助

在普通请求根对象合并以下字段，这不是完整请求：

```json
{
  "tools": [{
    "googleSearch": {
      "searchTypes": {"webSearch": {}, "imageSearch": {}}
    }
  }]
}
```

Banana 3、2.1、2 官方包含网页及图片搜索；Pro 只按网页搜索对接，使用 `"tools": [{"googleSearch": {}}]`，不沿用图片搜索配置。

响应可能含 `groundingMetadata`。应遵守 Google 来源归属和搜索建议展示要求；图片搜索不能用于检索真实人物图片。纯放大、SVG 分层不能同时开启搜索工具。

### 9.2 透明背景，仅 Banana 3

替换普通请求的 `generationConfig`：

```json
{
  "responseModalities": ["TEXT", "IMAGE"],
  "imageConfig": {
    "aspectRatio": "1:1", "imageSize": "2K", "background": "TRANSPARENT"
  }
}
```

`background` 枚举为 `AUTO`、`TRANSPARENT`、`OPAQUE`。透明输出要求 PNG；不指定输出 MIME 时，`TRANSPARENT` 应返回 RGBA PNG。不要同时要求 JPEG，或在提示词要求实底。验证透明效果要检查 alpha 通道，不仅看扩展名。

### 9.3 纯放大，仅 Banana 3

完整请求体示意，Base64 占位内容需要替换：

```json
{
  "contents": [{
    "role": "user",
    "parts": [{"inlineData": {"mimeType": "image/png", "data": "待放大图片Base64"}}]
  }],
  "generationConfig": {
    "responseModalities": ["IMAGE"],
    "imageConfig": {"task": "UPSCALE", "imageSize": "4K"}
  }
}
```

- 目标可用 `2K`、`4K`、`8K`，默认 `2K`，输入 1 至 14 张图。
- **不传文本、不传 `aspectRatio`、不传搜索工具**，比例沿用原图。
- 有输入宽高、像素面积和比例约束；`8K` 要求达到相应输入档位，不能把小图直接当作合格 `8K` 输入。详细限制见官方纯放大规则。
- 请求档位不一定等于实际宽高，应解码验证输出。

### 9.4 硬遮罩编辑，仅 Banana 3

编辑请求的 `parts` 使用以下结构：

```json
[
  {
    "inlineData": {"mimeType": "image/png", "data": "原图Base64"},
    "imageMetadata": {"referenceType": "BASE_IMAGE"}
  },
  {
    "inlineData": {"mimeType": "image/png", "data": "遮罩Base64"},
    "imageMetadata": {"referenceType": "MASK"}
  },
  {"text": "只把遮罩区域内的耳机改成黑色，保持其余部分不变。"}
]
```

遮罩必须是无损 PNG，与原图经过 EXIF 方向处理后的宽高一致。**白色可编辑、黑色保留**，至少一个白色像素；不要照搬其他接口的透明通道遮罩语义。原图还受官方 512 至 2K 档位及最大比例等约束。

### 9.5 SVG 与图层分解，仅 Banana 3

- `generationConfig.imageConfig.task: "SVG_LAYERING"` 配合普通文本/参考图请求；只支持单轮，不使用搜索或代码执行工具，可能同时返回 SVG 与 PNG 预览，需要保存所有最终 parts。
- 栅格图层分解是另一种请求：用提示词明确拆成背景、主体、文字等图层，`background` 省略或用 `AUTO`。不要强制全部透明，否则可能影响底层背景。
- 多图层耗时及响应体较大，不保证提示词张数等于返回张数，也不应把 SVG 和 PNG 预览误当成两次独立请求。

### 9.6 不在本接口承诺范围内

Google Interactions、Google Files 上传、Google Batch、Imagen `:predict`、视频生成不属于这里的接口。官方示例的 `input`、`response_format`、`previous_interaction_id` 不可直接放进 GenerateContent 请求。本项目原生模型操作仅开放 `generateContent`、`streamGenerateContent`、`countTokens`；`countTokens` 不是未来图片费用报价器。

## 10. 错误、超时与费用

Google 风格错误示例：

```json
{"error": {"code": 400, "status": "INVALID_ARGUMENT", "message": "具体错误原因"}}
```

| 现象 | 优先检查 |
| --- | --- |
| 400，分组不是 Gemini | Key 是否绑定正确分组 |
| 400，图片生成权限错误 | 分组生图权限；核验时已开启，但后续可能调整 |
| 400，未知字段/无效参数 | 是否混用 OpenAI/Interactions 参数、层级是否正确、模型是否支持规格 |
| 401 | Key 无效、撤销或认证头错误 |
| 403 或额度/余额错误 | 账户权限、Key 限制、余额、订阅、上游限制；以消息为准 |
| 404 | 路径错误、操作未开放、模型不存在，或误用 OpenAI Images |
| 413 | 参考图或 JSON 太大，压缩图片、减少张数 |
| 429 | 限流、并发、额度、在途余额限制；读取消息及可能返回的 `Retry-After` |
| 502/503/504、连接超时 | 上游异常、无可用容量、链路超时；不能据此断定没有费用 |
| 200 但没有图片 | 检查文本、`promptFeedback`、`finishReason`、流中错误 |

建议：

- 客户端可先设 600 秒超时；高分辨率/图层任务官方建议至少 300 秒。socket、SDK 和代理的超时语义不同，不是统一的任务总时长保证。
- Key 只保存在服务端，不放入公开网页、安装包或仓库；不记录认证头或整段图片 Base64。
- 保存时间、模型、HTTP 状态、`X-Client-Request-ID` 响应头、错误消息及用量摘要。跟踪 ID 不是幂等键。
- 临时错误采用有上限的退避；超时/断流先核实结果和用量，不无限重试。本文不承诺按客户端 ID 去重生成。
- 控制并发。高分辨率、搜索、多图层、历史参考图可能增加用量；文本倍率、Google 单价、图片张数或 `imageSize` 都不能单独决定本站账单。
- 本站结合渠道定价、分组配置和实际用量结算，兼容上游可配置 token 或图片计费。后台通用图片档位归一化不等于模型真实分辨率，不能根据显示的 `1K/2K/4K` 反推 `8K` 的像素或费用。

## 11. 核验依据

### 项目与线上

- 核验时活动版本：`0.1.275`；活动镜像源码 SHA：`a1afb0c7021696068d87a52ec292c12591832c50`。本地与此提交在本文涉及的后端实现上无差异。
- 只读检查活动实例、公开根地址、Nginx 路由、分组状态、可调度模型映射、最近 24 小时聚合生图记录；未读取客户提示词/图片作为示例，未公开账号密钥，未变更生产配置。
- [路由与平台分发](../backend/internal/server/routes/gateway.go)：原生入口、Images 平台限制。
- [Google 风格认证](../backend/internal/server/middleware/api_key_auth_google.go)：认证头和 URL Key 兼容。
- [原生处理器](../backend/internal/handler/gemini_v1beta_handler.go)：分组、映射、会话、签名。
- [原生转发](../backend/internal/service/gemini_messages_compat_service.go)：`ForwardNative`、响应保留、SSE。
- [生图权限](../backend/internal/service/gemini_image_generation_gate.go)、[结算](../backend/internal/service/gateway_usage_billing.go)、[图片档位](../backend/internal/service/image_billing_size.go)：权限和费用边界。

### Google 官方资料

核对日期为 2026-12-10。官方可能默认显示 Interactions 示例；本文采用 GenerateContent 版本，不交叉拼接两种协议。

- [原生生图指南](https://aistudio.google.com/docs/image-generation?generate-content=true)
- [原生生图指南 Markdown](https://aistudio.google.com/docs/image-generation.md?generate-content=true)
- [GenerateContent REST 参考](https://ai.google.dev/api/generate-content)
- [新版 REST 参考](https://aistudio.google.com/api-reference/generate-content/generate-content)
- [Nano Banana 3](https://aistudio.google.com/docs/models/gemini-nano-banana-3)
- [Nano Banana 2.1](https://aistudio.google.com/docs/models/gemini-nano-banana-2.1)
- [Gemini 3.1 Flash Image](https://aistudio.google.com/docs/models/gemini-3.1-flash-image)
- [Gemini 3 Pro Image](https://aistudio.google.com/docs/models/gemini-3-pro-image)
- [图片输入](https://ai.google.dev/gemini-api/docs/image-understanding)
- [思考与签名](https://aistudio.google.com/docs/thinking)
- [Google Gen AI Python SDK](https://googleapis.github.io/python-genai/)

本文未把全部官方能力等同于本站实测能力。生产接入前，请用自己的 Key 对选定模型及参数组合做最小验收，以实际响应和本站账单为准。
