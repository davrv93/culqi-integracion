# LMS simulado: responde POST /api/v1/interno/inscripcion como el LMS real (cuenta nueva la primera vez por correo).
import json, sys
from http.server import BaseHTTPRequestHandler, HTTPServer
vistos = set()
class H(BaseHTTPRequestHandler):
    def do_POST(self):
        n = int(self.headers.get('Content-Length', 0)); d = json.loads(self.rfile.read(n) or b'{}')
        if self.path != '/api/v1/interno/inscripcion' or len(self.headers.get('X-Interno-Clave', '')) < 32:
            self.send_response(404); self.end_headers(); return
        creado = d.get('email') not in vistos; vistos.add(d.get('email'))
        out = {'enlace': 'http://127.0.0.1:18979/enlace-de-prueba', 'vence': '2026-12-20T05:00:00Z', 'creado': creado, 'cohorts': d.get('cohorts')}
        b = json.dumps(out).encode(); self.send_response(200); self.send_header('Content-Type', 'application/json'); self.end_headers(); self.wfile.write(b)
        print('LMS inscribió', d.get('email'), d.get('cohorts'), 'nueva' if creado else 'existente', flush=True)
    def log_message(self, *a): pass
HTTPServer(('127.0.0.1', 18979), H).serve_forever()
