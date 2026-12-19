import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from threading import Thread
from unittest.mock import Mock

from helper import server


def test_http_only_entrypoint(monkeypatch):
    monkeypatch.setenv("TLS_MODE", "custom")
    monkeypatch.setattr(sys, "argv", ["helper.server"])
    run = Mock()
    monkeypatch.setattr(server.uvicorn, "run", run)
    server.main()
    run.assert_called_once()
    assert run.call_args.kwargs["port"] == 52426
    assert not any(k.startswith("ssl_") for k in run.call_args.kwargs)


def test_container_probe(monkeypatch):
    class Probe(BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(200 if self.path == "/healthz" else 404)
            self.end_headers()

    with ThreadingHTTPServer(("127.0.0.1", 0), Probe) as httpd:
        monkeypatch.setenv("HTTP_PROXY", "http://127.0.0.1:1")
        monkeypatch.setattr(server, "PORT", httpd.server_port)
        monkeypatch.setattr(sys, "argv", ["helper.server", "health"])
        thread = Thread(target=httpd.serve_forever, daemon=True)
        thread.start()
        try:
            server.main()
        finally:
            httpd.shutdown()
            thread.join()
