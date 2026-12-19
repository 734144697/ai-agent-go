#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""browserctl.py —— browserd 的命令行客户端（Go 工具经沙箱 RunCommand 调用）。

用法：
  browserctl.py <action> [base64(JSON参数)] [超时秒]
示例：
  browserctl.py health
  browserctl.py navigate <base64 of {"session":"s1","url":"https://…"}>

约定：
  - 参数走 base64(JSON)：彻底规避 shell 引号转义（密码含引号也安全）；
  - stdout 恒输出单行 compact JSON（execd SSE 按行投递且剥换行，单行最稳）；
  - daemon 响应 ok=false 时退出码 1（stdout 仍带完整 JSON 供 Go 侧解析错误原因）；
  - 连不上 daemon 退出码 2。
"""

import base64
import json
import sys
import urllib.error
import urllib.request

PORT = 8765


def main():
    if len(sys.argv) < 2:
        print(json.dumps({"ok": False, "error": "用法: browserctl.py <action> [base64参数] [超时秒]"},
                         ensure_ascii=False, separators=(",", ":")))
        sys.exit(2)
    action = sys.argv[1]
    payload = {}
    if len(sys.argv) > 2 and sys.argv[2]:
        try:
            payload = json.loads(base64.b64decode(sys.argv[2]).decode("utf-8"))
        except Exception as e:
            print(json.dumps({"ok": False, "error": f"参数 base64/JSON 解析失败: {e}"},
                             ensure_ascii=False, separators=(",", ":")))
            sys.exit(2)
    timeout = 180
    if len(sys.argv) > 3:
        try:
            timeout = max(1, int(sys.argv[3]))
        except ValueError:
            pass

    req = urllib.request.Request(
        f"http://127.0.0.1:{PORT}/{action}",
        data=json.dumps(payload, ensure_ascii=False).encode("utf-8"),
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            body = resp.read().decode("utf-8")
    except urllib.error.HTTPError as e:
        try:
            body = e.read().decode("utf-8")
        except Exception:
            body = json.dumps({"ok": False, "error": f"HTTP {e.code}"})
    except Exception as e:
        print(json.dumps({"ok": False, "error": f"无法连接浏览器服务: {e}"},
                         ensure_ascii=False, separators=(",", ":")))
        sys.exit(2)

    try:
        data = json.loads(body)
    except Exception:
        data = {"ok": False, "error": body[:200]}

    sys.stdout.write(json.dumps(data, ensure_ascii=False, separators=(",", ":")))
    sys.stdout.write("\n")
    sys.exit(0 if data.get("ok") else 1)


if __name__ == "__main__":
    main()
