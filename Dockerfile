FROM python:3.12-slim-bookworm AS base
ENV PYTHONUNBUFFERED=1 \
    PYTHONDONTWRITEBYTECODE=1 \
    DATA_DIR=/data \
    PATH="/app/.venv/bin:$PATH"
RUN command -v setpriv && test -s /etc/ssl/certs/ca-certificates.crt \
    && groupadd --gid 1000 helper \
    && useradd --uid 1000 --gid helper --create-home --no-log-init helper \
    && install -d -o helper -g helper -m 0700 /data
WORKDIR /app

FROM base AS deps
ENV UV_PYTHON_DOWNLOADS=never
COPY pyproject.toml uv.lock ./
RUN python -m pip install --no-cache-dir uv==0.13.10 \
    && uv sync --frozen --no-dev --no-cache --no-install-project

FROM deps AS ci
RUN uv sync --frozen --no-cache --no-install-project
COPY helper/ helper/
COPY tests/ tests/
USER helper
CMD ["python", "-m", "pytest", "-p", "no:cacheprovider", "-q"]

FROM base AS final
LABEL org.opencontainers.image.source="https://github.com/mskkjxjs/ustc-qoder-helper"
ENV HOME=/home/helper
COPY --from=deps /app/.venv /app/.venv
COPY helper/ helper/
COPY --chmod=0755 docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
EXPOSE 52426
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["python", "-m", "helper.server", "health"]
ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
CMD ["python", "-m", "helper.server"]
