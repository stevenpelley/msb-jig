import os, json, psycopg
from http.server import ThreadingHTTPServer, BaseHTTPRequestHandler
DSN=os.environ["DSN"]
class H(BaseHTTPRequestHandler):
    def log_message(self,*a): pass
    def do_GET(self):
        try:
            if self.path=="/healthz": body={"ok":True}
            else:
                with psycopg.connect(DSN,connect_timeout=5) as c:
                    c.execute("create table if not exists hits(id serial primary key, p text)")
                    c.execute("insert into hits(p) values(%s)",(self.path,))
                    body={"hits":c.execute("select count(*) from hits").fetchone()[0]}
            code=200
        except Exception as e: code,body=500,{"error":repr(e)}
        b=json.dumps(body).encode()
        self.send_response(code); self.send_header("Content-Length",str(len(b))); self.end_headers(); self.wfile.write(b)
ThreadingHTTPServer(("0.0.0.0",8080),H).serve_forever()
