"""Run the HTTP dashboard and its container health check."""

import sys
from urllib.request import ProxyHandler, build_opener

import uvicorn

PORT = 52426


def health():
    url = f"http://127.0.0.1:{PORT}/healthz"
    with build_opener(ProxyHandler({})).open(url, timeout=3) as response:
        if response.status != 200:
            raise RuntimeError("health check failed")


def main():
    command = sys.argv[1] if len(sys.argv) > 1 else "serve"
    if command == "health":
        health()
        return
    if command != "serve":
        raise SystemExit("Usage: python -m helper.server [serve|health]")
    uvicorn.run(
        "helper.main:app",
        host="0.0.0.0",
        port=PORT,
        workers=1,
        access_log=False,
        proxy_headers=False,
    )


if __name__ == "__main__":
    main()
