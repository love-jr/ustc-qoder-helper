import ipaddress
import ssl
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from threading import Thread

import pytest
from cryptography import x509

from helper import server


def test_auto_https_reuse_and_host_change(tmp_path, monkeypatch):
    monkeypatch.setenv("DATA_DIR", str(tmp_path))
    monkeypatch.setenv("TLS_MODE", "auto")
    monkeypatch.setenv("TLS_HOSTS", "example.org,192.0.2.10,2001:db8::1234")
    cert, key = server.tls_files(create=True)
    first = cert.read_bytes()
    assert server.tls_files(create=True) == (cert, key)
    assert cert.read_bytes() == first
    leaf = x509.load_pem_x509_certificate(first)
    names = leaf.extensions.get_extension_for_class(x509.SubjectAlternativeName).value
    assert "example.org" in names.get_values_for_type(x509.DNSName)
    assert ipaddress.ip_address("2001:db8::1234") in names.get_values_for_type(x509.IPAddress)
    monkeypatch.setenv("TLS_HOSTS", "example.com")
    server.tls_files(create=True)
    assert first != cert.read_bytes()
    with pytest.raises(ValueError):
        server.provision(tmp_path, "https://example.org:52426")


@pytest.mark.parametrize("tls", ["auto", "off"])
def test_container_probe(tmp_path, monkeypatch, tls):
    class Probe(BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(200 if self.path == "/healthz" else 404)
            self.end_headers()

    monkeypatch.setenv("DATA_DIR", str(tmp_path))
    monkeypatch.setenv("TLS_MODE", tls)
    cert, key = server.tls_files(create=True)
    with ThreadingHTTPServer(("127.0.0.1", 0), Probe) as httpd:
        if cert:
            context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            context.load_cert_chain(cert, key)
            httpd.socket = context.wrap_socket(httpd.socket, server_side=True)
        monkeypatch.setattr(server, "PORT", httpd.server_port)
        thread = Thread(target=httpd.serve_forever, daemon=True)
        thread.start()
        try:
            server.health(cert)
        finally:
            httpd.shutdown()
            thread.join()
