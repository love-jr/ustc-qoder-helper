"""Container entry point with HTTPS for deployments that publish a router port."""

import ipaddress
import os
import ssl
import sys
from datetime import UTC, datetime, timedelta
from pathlib import Path
from urllib.request import HTTPSHandler, ProxyHandler, build_opener

import uvicorn
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.x509.oid import ExtendedKeyUsageOID, NameOID

PORT = 52426


def names_for(hosts: str):
    names = []
    for entry in ("localhost", "127.0.0.1", "::1", *hosts.split(",")):
        host = entry.strip().strip("[]")
        if not host:
            continue
        try:
            name = x509.IPAddress(ipaddress.ip_address(host))
        except ValueError:
            if any(c in host for c in "/: *"):
                raise ValueError("TLS_HOSTS 请使用不含端口和协议的域名或 IP") from None
            name = x509.DNSName(host.encode("idna").decode("ascii"))
        if name not in names:
            names.append(name)
    return names


def provision(directory: Path, hosts: str):
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    key_file = directory / "server.key"
    cert_file = directory / "server.crt"
    names = x509.SubjectAlternativeName(names_for(hosts))
    now = datetime.now(UTC)
    if cert_file.exists() and key_file.exists():
        current = x509.load_pem_x509_certificate(cert_file.read_bytes())
        if (
            current.not_valid_after_utc > now + timedelta(days=7)
            and current.extensions.get_extension_for_class(x509.SubjectAlternativeName).value
            == names
        ):
            return cert_file, key_file

    key = ec.generate_private_key(ec.SECP256R1())
    subject = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "USTC Qoder Helper")])
    cert = (
        x509.CertificateBuilder()
        .subject_name(subject)
        .issuer_name(subject)
        .public_key(key.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(now - timedelta(minutes=5))
        .not_valid_after(now + timedelta(days=365))
        .add_extension(names, critical=False)
        .add_extension(x509.BasicConstraints(ca=False, path_length=None), critical=True)
        .add_extension(x509.ExtendedKeyUsage([ExtendedKeyUsageOID.SERVER_AUTH]), critical=False)
        .sign(key, hashes.SHA256())
    )
    tmp = key_file.with_suffix(".tmp")
    tmp.write_bytes(
        key.private_bytes(
            serialization.Encoding.PEM,
            serialization.PrivateFormat.PKCS8,
            serialization.NoEncryption(),
        )
    )
    tmp.chmod(0o600)
    tmp.replace(key_file)
    tmp = cert_file.with_suffix(".tmp")
    tmp.write_bytes(cert.public_bytes(serialization.Encoding.PEM))
    tmp.replace(cert_file)
    return cert_file, key_file


def tls_files(create=False):
    mode = os.getenv("TLS_MODE", "auto")
    if mode == "off":
        return None, None
    if mode == "custom":
        return Path(os.environ["TLS_CERT_FILE"]), Path(os.environ["TLS_KEY_FILE"])
    if mode != "auto":
        raise ValueError("TLS_MODE must be auto, custom or off")
    root = Path(os.getenv("DATA_DIR", "data")) / "tls"
    if create:
        return provision(root, os.getenv("TLS_HOSTS", ""))
    return root / "server.crt", root / "server.key"


def health(cert_file):
    handlers = [ProxyHandler({})]
    scheme = "http"
    if cert_file:
        scheme = "https"
        ctx = ssl.create_default_context(cafile=str(cert_file))
        # Allow a mounted leaf certificate without a localhost SAN for the loopback probe.
        ctx.verify_flags |= ssl.VERIFY_X509_PARTIAL_CHAIN
        ctx.check_hostname = False
        handlers.append(HTTPSHandler(context=ctx))
    with build_opener(*handlers).open(
        f"{scheme}://127.0.0.1:{PORT}/healthz", timeout=3
    ) as response:
        if response.status != 200:
            raise RuntimeError("health check failed")


def main():
    command = sys.argv[1] if len(sys.argv) > 1 else "serve"
    cert, key = tls_files(create=command == "serve")
    if command == "health":
        health(cert)
        return
    if command == "fingerprint":
        if not cert:
            raise SystemExit("HTTPS disabled")
        leaf = x509.load_pem_x509_certificate(cert.read_bytes())
        print(leaf.fingerprint(hashes.SHA256()).hex(":").upper())
        return
    if command != "serve":
        raise SystemExit("Usage: python -m helper.server [serve|health|fingerprint]")
    uvicorn.run(
        "helper.main:app",
        host="0.0.0.0",
        port=PORT,
        workers=1,
        access_log=False,
        proxy_headers=False,
        ssl_certfile=str(cert) if cert else None,
        ssl_keyfile=str(key) if key else None,
    )


if __name__ == "__main__":
    main()
