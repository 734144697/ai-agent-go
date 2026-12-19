#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""browserd.py —— 沙箱内浏览器守护进程（browser_* 工具的执行面）。

架构：
  - stdlib ThreadingHTTPServer 只绑 127.0.0.1:8765（容器外不可达）；
  - Playwright sync API 非线程安全 → 所有浏览器操作经单一执行线程 + 队列串行执行，
    HTTP 层并发接收、阻塞等结果；
  - 按会话 ID（聊天会话）维护独立标签页：同会话串行（上层 409 保证）、跨会话互不干扰；
    cookie 共享同一持久化 profile（/workspace/.browser/profile，随工作区快照持久）；
  - Chromium 懒启动：health 可用不代表浏览器已启动，首次会话操作才拉起。

调用方式（经 browserctl.py）：
  POST /<action>  body={"session": "<会话ID>", ...参数}
统一响应（单行 compact JSON）：
  {"ok": true, ...结果} / {"ok": false, "error": "中文错误（直接给模型看）"}

安全约定：
  - 请求体可能含密码（login/fill），日志只打 action + session + 结果，绝不打请求体；
  - 响应绝不回显密码/已填文本；
  - URL 仅允许 http/https，拒绝沙箱内部地址。
"""

import json
import os
import re
import sys
import threading
import time
import queue
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlparse

from playwright.sync_api import sync_playwright, TimeoutError as PWTimeout

PORT = int(os.environ.get("BROWSERD_PORT", "8765"))
PROFILE_DIR = os.environ.get("BROWSER_PROFILE_DIR", "/workspace/.browser/profile")
OUTPUTS_DIR = "/workspace/outputs"
PID_FILE = "/tmp/browserd.pid"
SESSION_IDLE_SECONDS = 15 * 60   # 标签页空闲回收
MAX_ELEMENTS = 300               # snapshot 元素上限
PREVIEW_ELEMENTS = 30            # navigate/login/click 后的简版预览元素数
MAX_BODY = 2 * 1024 * 1024       # 请求体上限

CHROMIUM_ARGS = [
    "--no-sandbox",              # 容器内 root 运行必需
    "--disable-gpu",
    "--disable-dev-shm-usage",
    "--disk-cache-dir=/tmp/chrome-cache",  # 缓存不进 profile → 快照小
    "--disk-cache-size=33554432",          # 32MB
    "--disable-features=Translate",
    "--hide-scrollbars",
]


class UserError(Exception):
    """业务错误：消息直接作为 error 回传给模型自纠。"""


# ----- 单线程执行器：所有 Playwright 操作在这里串行执行 -----

class Worker:
    def __init__(self):
        self.q = queue.Queue()
        self.thread = threading.Thread(target=self._run, daemon=True, name="browser-worker")

    def start(self):
        self.thread.start()

    def submit(self, fn, timeout=150):
        box = {"done": threading.Event()}
        self.q.put((fn, box))
        if not box["done"].wait(timeout):
            raise UserError("浏览器操作超时，请稍后重试")
        if box.get("error") is not None:
            raise box["error"]
        return box.get("result")

    def _run(self):
        while True:
            fn, box = self.q.get()
            try:
                box["result"] = fn()
            except Exception as e:  # noqa: BLE001 —— 错误统一回传调用方
                box["error"] = e
            finally:
                box["done"].set()


# ----- 浏览器状态（仅 worker 线程可写；health 只读计数） -----

class Browser:
    def __init__(self):
        self.pw = None
        self.context = None
        self.sessions = {}  # sid -> {"page":, "epoch":, "last":}

    def ensure(self):
        if self.context is not None:
            return
        os.makedirs(PROFILE_DIR, exist_ok=True)
        self.pw = sync_playwright().start()
        self.context = self.pw.chromium.launch_persistent_context(
            PROFILE_DIR,
            headless=True,
            args=CHROMIUM_ARGS,
            viewport={"width": 1366, "height": 900},
            locale="zh-CN",
            timezone_id="Asia/Shanghai",
        )

    def session(self, sid):
        """取或建会话标签页；页面被站点关闭时优先收养游离页（target=_blank 等）。"""
        s = self.sessions.get(sid)
        if s and not s["page"].is_closed():
            s["last"] = time.time()
            return s
        self.ensure()
        owned = {x["page"] for x in self.sessions.values() if not x["page"].is_closed()}
        free = [p for p in self.context.pages if p not in owned and not p.is_closed()]
        page = free[-1] if free else self.context.new_page()
        s = {"page": page, "epoch": 0, "last": time.time()}
        self.sessions[sid] = s
        return s

    def gc_sessions(self):
        now = time.time()
        for sid in list(self.sessions.keys()):
            s = self.sessions[sid]
            if now - s["last"] > SESSION_IDLE_SECONDS:
                try:
                    if not s["page"].is_closed():
                        s["page"].close()
                except Exception:
                    pass
                self.sessions.pop(sid, None)


# ----- 页面操作（全部在 worker 线程内执行） -----

# snapshot/find 交互元素选择器：覆盖语义元素 + 老 system 常见的 onclick/可编辑元素 + 标题
ELEMENT_SELECTOR = (
    'a, button, input, select, textarea, '
    '[role="button"], [role="link"], [role="tab"], [role="menuitem"], '
    '[role="checkbox"], [role="radio"], [role="combobox"], [role="option"], '
    '[onclick], [contenteditable="true"], h1, h2, h3'
)

# JS：收集可见交互元素并打 data-ai-ref（每次全量重打，ref = e<序号>）
COLLECT_JS = """
(maxElems) => {
  const out = [];
  const vis = el => !!(el.offsetWidth || el.offsetHeight || el.getClientRects().length);
  document.querySelectorAll('[data-ai-ref]').forEach(el => el.removeAttribute('data-ai-ref'));
  for (const el of document.querySelectorAll(%s)) {
    if (!vis(el)) continue;
    let name = (el.getAttribute('aria-label') || '').trim();
    if (!name && el.labels && el.labels.length) name = el.labels[0].innerText.trim();
    if (!name) name = (el.placeholder || '').trim();
    if (!name) name = (el.innerText || '').trim().replace(/\\s+/g, ' ');
    if (!name && el.type !== 'password' && el.value) name = String(el.value).trim();
    if (!name) name = (el.title || '').trim();
    if (el.tagName === 'A' && !name) name = el.getAttribute('href') || '';
    const rec = { tag: el.tagName.toLowerCase(), name: String(name).slice(0, 60) };
    if (el.type) rec.input_type = el.type;
    if (el.tagName === 'A' && el.getAttribute('href')) rec.href = String(el.href).slice(0, 80);
    el.setAttribute('data-ai-ref', 'e' + (out.length + 1));
    out.push(rec);
    if (out.length >= maxElems) break;
  }
  return { url: location.href, title: document.title, elements: out,
           truncated: out.length >= maxElems };
}
""" % json.dumps(ELEMENT_SELECTOR)

# JS：登录启发式——找可见密码框 + 其前面最近的可见文本框（返回元素，供 fill）
FIND_LOGIN_JS = """
() => {
  const vis = el => !!(el.offsetWidth || el.offsetHeight || el.getClientRects().length);
  const pw = [...document.querySelectorAll('input[type=password]')].filter(vis)[0];
  if (!pw) return null;
  const inputs = [...document.querySelectorAll('input')].filter(i => {
    if (i === pw || !vis(i)) return false;
    const t = (i.type || 'text').toLowerCase();
    return ['text', 'email', 'tel', '', 'number'].includes(t);
  });
  const before = inputs.filter(i => i.compareDocumentPosition(pw) & Node.DOCUMENT_POSITION_FOLLOWING);
  return before.length ? before[before.length - 1] : (inputs[0] || null);
}
"""

# JS：登录提交按钮——密码框所在 form 内优先，文本匹配 登录/login/下一步，兜底 type=submit
FIND_SUBMIT_JS = """
() => {
  const vis = el => !!(el.offsetWidth || el.offsetHeight || el.getClientRects().length);
  const pw = [...document.querySelectorAll('input[type=password]')].filter(vis)[0];
  const scope = (pw && pw.closest('form')) || document;
  const btns = [...scope.querySelectorAll('button, input[type=submit], [role=button], a')].filter(vis);
  const re = /(登\\s*[录入]|login|sign\\s*in|submit|下一步|立即)/i;
  let b = btns.find(el => re.test((el.innerText || el.value || el.getAttribute('aria-label') || '').trim()));
  if (!b) b = scope.querySelector('button[type=submit], input[type=submit]');
  if (!b) b = btns.find(el => (el.innerText || el.value || '').trim());
  return b || null;
}
"""

# 沙箱自身回环地址不作为浏览目标（browserd/execd 监听于此）。
# 注意：host.docker.internal（宿主机）不拦——内网系统常部署在宿主机/内网，
# 且沙箱的 execute 工具本就能直接访问宿主机端口，拦截不构成安全边界。
BLOCKED_HOSTS = {"127.0.0.1", "localhost", "::1"}


def check_url(url):
    url = (url or "").strip()
    if not re.match(r"^https?://", url, re.I):
        raise UserError("URL 必须以 http:// 或 https:// 开头")
    host = (urlparse(url).hostname or "").lower()
    if host in BLOCKED_HOSTS or host.startswith("169.254."):
        raise UserError("不允许访问沙箱内部地址")
    return url


def ref_locator(page, ref):
    if not re.match(r"^e\d+$", ref or ""):
        raise UserError("ref 格式不正确（应为 snapshot 返回的 e数字）")
    loc = page.locator(f'[data-ai-ref="{ref}"]')
    n = loc.count()
    if n == 0:
        raise UserError("元素不存在（页面可能已刷新变化），请重新调用 browser_snapshot 获取最新元素列表")
    if n > 1:
        raise UserError("元素不唯一，请重新调用 browser_snapshot 后重试")
    return loc.first


def format_elements(els):
    lines = []
    for i, e in enumerate(els, 1):
        tag = e.get("tag", "?")
        name = (e.get("name") or "").strip()
        it = e.get("input_type")
        href = e.get("href")
        desc = tag
        if it:
            desc += f"({it})"
        if name:
            desc += f"  {name}"
        if href:
            desc += f"  -> {href}"
        lines.append(f"[e{i}] {desc}")
    return lines


class Actions:
    def __init__(self, browser: Browser):
        self.b = browser
        self.started_at = time.time()

    # ---- 基础 ----

    def health(self):
        return {
            "ok": True,
            "uptime_s": int(time.time() - self.started_at),
            "sessions": len(self.b.sessions),
            "browser": self.b.context is not None,
        }

    def page_state(self, s, preview=0, extra=None):
        page = s["page"]
        out = {"ok": True, "url": page.url, "title": (page.title() or "")[:100], "epoch": s["epoch"]}
        if extra:
            out.update(extra)
        if preview > 0:
            try:
                info = page.evaluate(COLLECT_JS, preview)
                out["preview"] = format_elements(info["elements"])[:preview]
                out["url"], out["title"] = info["url"], (info["title"] or "")[:100]
            except Exception as e:  # 预览失败不阻断主操作
                out["preview_error"] = str(e)[:120]
        return out

    # ---- 动作 ----

    def navigate(self, sid, p):
        url = check_url(p.get("url"))
        s = self.b.session(sid)
        s["page"].goto(url, wait_until="domcontentloaded", timeout=45000)
        try:
            s["page"].wait_for_load_state("networkidle", timeout=3000)
        except PWTimeout:
            pass  # 长轮询页面永远到不了 networkidle
        s["epoch"] += 1
        return self.page_state(s, preview=PREVIEW_ELEMENTS)

    def snapshot(self, sid, p):
        s = self.b.session(sid)
        cap = p.get("max_elements") or MAX_ELEMENTS
        cap = max(30, min(int(cap), 500))
        info = s["page"].evaluate(COLLECT_JS, cap)
        return {
            "ok": True,
            "url": info["url"],
            "title": (info["title"] or "")[:100],
            "epoch": s["epoch"],
            "text": format_elements(info["elements"]),
            "count": len(info["elements"]),
            "truncated": info["truncated"],
        }

    def click(self, sid, p):
        s = self.b.session(sid)
        page = s["page"]
        before_url = page.url
        pre_pages = set(self.b.context.pages) if self.b.context else set()
        ref_locator(page, p.get("ref")).click(timeout=10000)
        try:
            page.wait_for_load_state("domcontentloaded", timeout=3000)
        except PWTimeout:
            pass
        # target=_blank：新开的页成为本会话当前页（常见“点开报表新窗口”场景）
        new_pages = [x for x in self.b.context.pages if x not in pre_pages and not x.is_closed()]
        if new_pages:
            s["page"] = new_pages[-1]
            try:
                s["page"].wait_for_load_state("domcontentloaded", timeout=5000)
            except PWTimeout:
                pass
        changed = s["page"].url != before_url or s["page"] is not page
        s["epoch"] += 1
        return self.page_state(s, preview=20, extra={"changed": changed})

    def fill(self, sid, p):
        s = self.b.session(sid)
        page = s["page"]
        text = "" if p.get("text") is None else str(p.get("text"))
        loc = ref_locator(page, p.get("ref"))
        loc.fill(text, timeout=8000)
        if p.get("press_enter"):
            loc.press("Enter", timeout=5000)
            try:
                page.wait_for_load_state("domcontentloaded", timeout=3000)
            except PWTimeout:
                pass
            s["epoch"] += 1
            return self.page_state(s, preview=15)
        return self.page_state(s)

    def login(self, sid, p):
        url = check_url(p.get("url"))
        username = p.get("username")
        password = p.get("password")
        if not username or not password:
            raise UserError("缺少账号或密码")
        s = self.b.session(sid)
        page = s["page"]
        page.goto(url, wait_until="domcontentloaded", timeout=45000)
        try:
            page.wait_for_load_state("networkidle", timeout=3000)
        except PWTimeout:
            pass
        s["epoch"] += 1

        user_el = page.evaluate_handle(FIND_LOGIN_JS)
        if not user_el or not user_el.as_element():
            raise UserError("未找到账号输入框（可能已登录，或登录表单结构特殊），"
                            "请调用 browser_snapshot 查看页面后用 browser_fill_secret 手动填写")
        user_el.as_element().fill(str(username), timeout=8000)

        pw_loc = page.locator("input[type=password]").first
        pw_loc.fill(str(password), timeout=8000)

        submit = page.evaluate_handle(FIND_SUBMIT_JS)
        before_url = page.url
        if submit and submit.as_element():
            try:
                submit.as_element().click(timeout=8000)
            except Exception:
                page.evaluate("el => el.click()", submit.as_element())
        else:
            pw_loc.press("Enter", timeout=5000)

        # 等待跳转/登录态生效：最多 10s 内轮询“密码框消失或 URL 变化”
        deadline = time.time() + 10
        while time.time() < deadline:
            time.sleep(0.5)
            try:
                if page.url != before_url or page.locator("input[type=password]").count() == 0:
                    break
            except Exception:
                break
        try:
            page.wait_for_load_state("domcontentloaded", timeout=3000)
        except PWTimeout:
            pass
        try:
            still = page.locator("input[type=password]").count() > 0 and page.url == before_url
        except Exception:
            still = False
        s["epoch"] += 1
        extra = {
            "still_on_login": still,
            "hint": "登录后仍停留在登录页，可能账号密码有误或需要验证码，"
                    "请 browser_snapshot 查看页面（验证码可 browser_screenshot 截图向用户求助）" if still
                    else "登录流程已提交",
        }
        return self.page_state(s, preview=PREVIEW_ELEMENTS, extra=extra)

    def read(self, sid, p):
        s = self.b.session(sid)
        max_chars = p.get("max_chars") or 20000
        max_chars = max(1000, min(int(max_chars), 60000))
        text = s["page"].evaluate("() => document.body ? document.body.innerText : ''") or ""
        truncated = len(text) > max_chars
        return {
            "ok": True,
            "url": s["page"].url,
            "title": (s["page"].title() or "")[:100],
            "text": text[:max_chars],
            "truncated": truncated,
        }

    def find(self, sid, p):
        text = (p.get("text") or "").strip()
        if not text:
            raise UserError("缺少要查找的文本")
        s = self.b.session(sid)
        info = s["page"].evaluate(COLLECT_JS, MAX_ELEMENTS)
        kw = text.lower()
        hits = [
            (i, e) for i, e in enumerate(info["elements"], 1)
            if kw in (e.get("name") or "").lower()
            or kw in (e.get("href") or "").lower()
            or kw in (e.get("input_type") or "").lower()
        ]
        out = self.page_state(s)
        out["text"] = [f"[e{i}] {e['tag']}" + (f"({e.get('input_type')})" if e.get("input_type") else "")
                       + f"  {e.get('name','')}" + (f"  -> {e['href']}" if e.get("href") else "")
                       for i, e in hits[:20]]
        out["count"] = len(hits)
        if not hits:
            out["hint"] = "没有匹配的交互元素；文本可能在正文里（用 browser_read_page 读取），或元素不可见"
        return out

    def screenshot(self, sid, p):
        s = self.b.session(sid)
        name = re.sub(r"[^0-9A-Za-z_\-一-龥]+", "_", (p.get("name") or "page").strip())[:30] or "page"
        os.makedirs(OUTPUTS_DIR, exist_ok=True)
        path = os.path.join(OUTPUTS_DIR, f"browser-{name}-{int(time.time() * 1000)}.png")
        s["page"].screenshot(path=path, full_page=bool(p.get("full_page")))
        return {"ok": True, "path": path, "url": s["page"].url}

    def wait(self, sid, p):
        s = self.b.session(sid)
        page = s["page"]
        timeout = max(1000, min(int(p.get("timeout_ms") or 15000), 60000))
        text = (p.get("text") or "").strip()
        try:
            if text:
                page.get_by_text(text).first.wait_for(state="visible", timeout=timeout)
                return {"ok": True, "found": True, "url": page.url}
            page.wait_for_load_state("networkidle", timeout=timeout)
            return {"ok": True, "found": True, "url": page.url}
        except PWTimeout:
            return {"ok": True, "found": False, "url": page.url,
                    "hint": "等待超时：页面可能仍在加载或文本未出现，可 browser_snapshot 查看当前状态"}

    def scroll(self, sid, p):
        s = self.b.session(sid)
        page = s["page"]
        d = (p.get("direction") or "down").lower()
        if d == "top":
            page.evaluate("window.scrollTo(0, 0)")
        elif d == "bottom":
            page.evaluate("window.scrollTo(0, document.body.scrollHeight)")
        else:
            step = "innerHeight * 0.8" if d == "down" else "-innerHeight * 0.8"
            page.evaluate(f"window.scrollBy(0, {step})")
        return self.page_state(s)

    def close_session(self, sid, p):
        s = self.b.sessions.pop(sid, None)
        if s:
            try:
                if not s["page"].is_closed():
                    s["page"].close()
            except Exception:
                pass
        return {"ok": True}


ACTIONS = {
    "health", "navigate", "snapshot", "click", "fill", "login",
    "read", "find", "screenshot", "wait", "scroll", "close_session",
}


# ----- HTTP 层 -----

class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):  # 默认日志带请求行，重定向到 stderr 简化
        pass

    def _send(self, obj, status=200):
        body = json.dumps(obj, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        action = self.path.strip("/").split("/")[0]
        t0 = time.time()
        try:
            length = min(int(self.headers.get("Content-Length") or 0), MAX_BODY)
            raw = self.rfile.read(length) if length else b"{}"
            try:
                payload = json.loads(raw or b"{}")
            except Exception:
                raise UserError("请求体不是合法 JSON")
            if not isinstance(payload, dict):
                raise UserError("请求体必须是 JSON 对象")

            if action not in ACTIONS:
                raise UserError(f"未知操作: {action}")

            # health 不碰浏览器，直接回（不进 worker 队列）
            if action == "health":
                self._send(APP.health())
                return

            sid = str(payload.get("session") or "").strip()
            if not sid:
                raise UserError("缺少 session（会话 ID）")

            fn = getattr(APP, action)
            result = WORKER.submit(lambda: fn(sid, payload))
            self._send(result)
            _log(action, sid, True, time.time() - t0)
        except UserError as e:
            self._send({"ok": False, "error": str(e)})
            _log(action, "?", False, time.time() - t0, str(e))
        except Exception as e:  # noqa: BLE001 —— 兜底转模型可读错误
            msg = f"浏览器操作内部错误: {type(e).__name__}: {e}"
            self._send({"ok": False, "error": msg[:300]})
            _log(action, "?", False, time.time() - t0, msg[:200])

    def do_GET(self):
        self._send({"ok": True, "service": "browserd"})


def _log(action, sid, ok, dur, err=None):
    # 绝不打请求体（含密码）；只打动作、会话、结果与耗时
    line = f"[{time.strftime('%H:%M:%S')}] {action} sid={sid} ok={ok} {dur:.2f}s"
    if err:
        line += f" err={err}"
    print(line, flush=True)


def main():
    global APP, WORKER
    APP = Actions(Browser())
    WORKER = Worker()
    WORKER.start()

    # 退出时干净回收浏览器（kill 本进程 → atexit 停 Playwright → Chromium 一并退出，
    # 避免 chromium 残留占住 profile 锁导致下次起不来）
    import atexit
    import signal

    def shutdown(signum=None, frame=None):
        if APP.b.pw is not None:
            try:
                APP.b.pw.stop()
            except Exception:
                pass
        sys.exit(0)

    atexit.register(shutdown)
    signal.signal(signal.SIGTERM, shutdown)

    with open(PID_FILE, "w") as f:
        f.write(str(os.getpid()))

    # 标签页空闲回收（提交到 worker 线程串行执行，与页面操作互斥）
    def reaper():
        while True:
            time.sleep(60)
            try:
                WORKER.submit(APP.b.gc_sessions, timeout=30)
            except Exception:
                pass

    threading.Thread(target=reaper, daemon=True, name="browser-gc").start()

    srv = ThreadingHTTPServer(("127.0.0.1", PORT), Handler)
    srv.daemon_threads = True
    print(f"browserd listening on 127.0.0.1:{PORT}, profile={PROFILE_DIR}", flush=True)
    srv.serve_forever()


if __name__ == "__main__":
    main()
