# 自定义沙箱镜像：python 运行时 + Playwright Chromium（browser_* 浏览器工具的运行环境）
# 基座保持 python:3.13-slim（find/grep/shell 等现有依赖不变），叠加浏览器层。
#
# 构建：docker build -t ai-agent-sandbox:latest server/docker/sandbox/
# 启用：.env 里 SANDBOX_IMAGE=ai-agent-sandbox:latest
# 注意：镜像必须存在于 OpenSandbox 服务端所在的 Docker 宿主机上（单机部署 build 一次即可；
#       分机/K8s 部署推到镜像仓库后改 SANDBOX_IMAGE 指向仓库地址）。
FROM python:3.13-slim

# 国内网络加速：apt/pip 走华为云源；Playwright 浏览器二进制走 npmmirror（华为镜像站不托管 playwright 二进制）。
# 海外环境构建时用 --build-arg 覆盖回官方源（如 --build-arg APT_MIRROR=deb.debian.org）。
ARG APT_MIRROR=mirrors.huaweicloud.com
ARG PIP_INDEX=https://mirrors.huaweicloud.com/repository/pypi/simple
ARG PLAYWRIGHT_DL_HOST=https://cdn.npmmirror.com/binaries/playwright
ENV PLAYWRIGHT_DOWNLOAD_HOST=${PLAYWRIGHT_DL_HOST}

# CJK 字体（中文页面/验证码渲染）+ procps（pkill/pgrep，daemon 冷启动清理残留进程用）
# + libatomic1（playwright 驱动自带的 node 依赖：缺它 --with-deps 装依赖前就崩）
RUN sed -i "s|deb.debian.org|${APT_MIRROR}|g; s|security.debian.org|${APT_MIRROR}|g" \
        /etc/apt/sources.list.d/debian.sources /etc/apt/sources.list 2>/dev/null || true \
    && apt-get update \
    && apt-get install -y --no-install-recommends fonts-noto-cjk procps libatomic1 \
    && rm -rf /var/lib/apt/lists/*

# Playwright（锁版本保证可重复构建）+ Chromium 及其系统依赖（--with-deps 走 apt）
RUN pip install --no-cache-dir -i ${PIP_INDEX} playwright==1.65.2 \
    && python -m playwright install --with-deps chromium \
    && apt-get clean && rm -rf /var/lib/apt/lists/*

# 浏览器守护进程（常驻，按会话多标签页）+ 客户端 CLI（Go 工具经 RunCommand 调用）
COPY browserd.py browserctl.py /opt/browser/

WORKDIR /workspace
