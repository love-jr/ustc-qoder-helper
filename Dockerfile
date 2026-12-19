FROM python:3.12-slim-bookworm AS base
RUN apt-get update && apt-get install -y --no-install-recommends libatomic1 libstdc++6 \
    && rm -rf /var/lib/apt/lists/*

FROM base AS deps
WORKDIR /app
COPY pyproject.toml uv.lock ./
ENV PLAYWRIGHT_BROWSERS_PATH=/pw UV_PYTHON_DOWNLOADS=never
RUN python -m pip install --no-cache-dir uv==0.13.10 \
    && uv sync --frozen --no-dev --no-cache --no-install-project \
    && uv export --quiet --frozen --only-dev --no-emit-project -o /dev-requirements.txt \
    && .venv/bin/playwright install --only-shell chromium \
    && mkdir /browsers \
    && cp -a /pw/chromium_headless_shell-* /browsers/

FROM base AS runtime
LABEL org.opencontainers.image.source="https://github.com/mskkjxjs/ustc-qoder-helper"
ENV PYTHONUNBUFFERED=1 \
    PYTHONDONTWRITEBYTECODE=1 \
    PLAYWRIGHT_BROWSERS_PATH=/browsers \
    DATA_DIR=/data \
    PATH="/app/.venv/bin:$PATH"

# Playwright's Debian 12 Chromium dependencies, without Xvfb or other browsers.
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates util-linux fonts-liberation fonts-wqy-zenhei libasound2 \
      libatk-bridge2.0-0 libatk1.0-0 libatspi2.0-0 libcairo2 libcups2 \
      libdbus-1-3 libdrm2 libgbm1 libglib2.0-0 libnspr4 libnss3 libpango-1.0-0 \
      libx11-6 libxcb1 libxcomposite1 libxdamage1 libxext6 libxfixes3 \
      libxkbcommon0 libxrandr2 \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 1000 helper \
    && useradd --uid 1000 --gid helper --create-home --no-log-init helper \
    && install -d -o helper -g helper -m 0700 /data
WORKDIR /app
COPY --from=deps /browsers /browsers
COPY --from=deps /app/.venv /app/.venv
COPY helper/ helper/
EXPOSE 52426
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["python", "-m", "helper.server", "health"]

FROM runtime AS ci
COPY --from=deps /dev-requirements.txt /tmp/dev-requirements.txt
RUN /usr/local/bin/python -m pip --python /app/.venv/bin/python install --no-cache-dir --require-hashes -r /tmp/dev-requirements.txt
COPY tests/ tests/
COPY pyproject.toml ./
USER helper
ENV RUN_BROWSER_TESTS=1
CMD ["python", "-m", "pytest", "-p", "no:cacheprovider", "-q"]

FROM runtime AS final
ENV HOME=/home/helper
COPY --chmod=0755 docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
CMD ["python", "-m", "helper.server"]
