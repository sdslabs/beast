"""Small status service backed by Redis, using only the standard library."""
import socket
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse


def settings():
    values = {}
    with open("/etc/app/app.conf") as config:
        for line in config:
            key, _, value = line.strip().partition("=")
            values[key] = value
    return values


def redis(*command):
    config = settings()
    with socket.create_connection((config["REDIS_HOST"], int(config["REDIS_PORT"])), timeout=3) as conn:
        reader = conn.makefile("rb")

        def send(*parts):
            message = f"*{len(parts)}\r\n" + "".join(f"${len(p.encode())}\r\n{p}\r\n" for p in parts)
            conn.sendall(message.encode())
            line = reader.readline().decode().rstrip("\r\n")
            if line.startswith("-"):
                raise RuntimeError(line[1:])
            if line.startswith("$"):
                size = int(line[1:])
                return None if size < 0 else reader.read(size + 2)[:-2].decode()
            return line[1:]

        send("AUTH", config["REDIS_PASSWORD"])
        return send(*command)


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        url = urlparse(self.path)
        try:
            if url.path == "/status":
                body, code = f"cache: {redis('PING')}\n", 200
            elif url.path == "/get":
                key = parse_qs(url.query).get("key", [""])[0]
                value = redis("GET", key)
                body, code = (value + "\n", 200) if value is not None else ("not found\n", 404)
            else:
                body, code = "not found\n", 404
        except Exception as error:  # report any cache problem on the status page
            body, code = f"cache unreachable: {error}\n", 503
        self.send_response(code)
        self.end_headers()
        self.wfile.write(body.encode())


ThreadingHTTPServer(("0.0.0.0", 8080), Handler).serve_forever()
