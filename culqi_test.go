package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	tokenTarjeta = "tkn_test_AbCdEfGhIjKlMnOp"
	tokenYape    = "ype_test_QrStUvWxYz012345"
	secretaPrb   = "sk_test_secretadeprueba1"
)

// lmsOK responde como el LMS: crea (o reutiliza) la cuenta y firma un enlace.
func lmsOK(creado bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		responder(w, 200, map[string]any{"enlace": "https://lms/api/v1/auth/enlace?t=x", "vence": "2026-12-20T00:00:00Z", "creado": creado})
	}
}

// culqiFalso simula POST /v2/charges. resp decide la respuesta según el cuerpo recibido.
func culqiFalso(t *testing.T, s *Servidor, resp func(body map[string]any) (int, map[string]any)) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	f := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if r.URL.Path != "/v2/charges" || r.Header.Get("Authorization") != "Bearer "+secretaPrb {
			w.WriteHeader(401)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		code, out := resp(body)
		responder(w, code, out)
	}))
	t.Cleanup(f.Close)
	c, err := nuevoCulqi("pk_test_publicadeprueba1", secretaPrb, f.URL)
	if err != nil {
		t.Fatal(err)
	}
	s.culqi, s.limPago = c, nuevoLimitador(100, time.Hour)
	return &n
}

func cargoOK(body map[string]any) (int, map[string]any) {
	return 201, map[string]any{"object": "charge", "id": "chr_test_0123456789abcdef", "amount": body["amount"], "currency_code": "PEN",
		"outcome": map[string]any{"type": "venta_exitosa"}}
}

func pagar(t *testing.T, srv *httptest.Server, cuerpo map[string]any, origen string) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(cuerpo)
	req, _ := http.NewRequest("POST", srv.URL+"/api/pago", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if origen != "" {
		req.Header.Set("Origin", origen)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(res.Body).Decode(&m)
	return res.StatusCode, m
}

func datosPago(token string, cursos ...string) map[string]any {
	if len(cursos) == 0 {
		cursos = []string{"web-clickhouse"}
	}
	return map[string]any{"nombre": "Ana Torres", "email": "Ana@Correo.pe", "telefono": "987 654 321", "cursos": cursos, "token": token}
}

const origenOK = "https://jmd-learn.online"

func TestPagoCuentaNuevaInscribeYMuestraEnlace(t *testing.T) {
	s, srv := servidorPrueba(t, lmsOK(true))
	var recibido map[string]any
	culqiFalso(t, s, func(b map[string]any) (int, map[string]any) { recibido = b; return cargoOK(b) })
	code, m := pagar(t, srv, datosPago(tokenTarjeta), origenOK)
	if code != 200 || m["inscrito"] != true || m["cuenta_nueva"] != true || m["enlace"] == nil {
		t.Fatalf("respuesta %d %v", code, m)
	}
	if recibido["amount"] != float64(1000) || recibido["currency_code"] != "PEN" || recibido["source_id"] != tokenTarjeta || recibido["email"] != "ana@correo.pe" {
		t.Fatalf("cargo enviado a Culqi: %v", recibido)
	}
	if len(s.sols) != 1 || s.sols[0].Estado != "aprobada" || s.sols[0].Cargo != "chr_test_0123456789abcdef" || s.sols[0].Metodo != "culqi-tarjeta" || s.sols[0].Foto != "" {
		t.Fatalf("solicitud guardada: %+v", s.sols[0])
	}
}

func TestPagoPaqueteCobraPrecioDelPaquete(t *testing.T) {
	s, srv := servidorPrueba(t, lmsOK(true))
	var monto any
	culqiFalso(t, s, func(b map[string]any) (int, map[string]any) { monto = b["amount"]; return cargoOK(b) })
	ids := []string{s.cfg.Cursos[0].ID, s.cfg.Cursos[1].ID, s.cfg.Cursos[2].ID}
	code, m := pagar(t, srv, datosPago(tokenYape, ids...), origenOK)
	if code != 200 || monto != float64(s.cfg.PrecioPaquete*100) || s.sols[0].Metodo != "culqi-yape" {
		t.Fatalf("respuesta %d %v, monto %v", code, m, monto)
	}
}

func TestPagoCuentaExistenteNoMuestraEnlace(t *testing.T) {
	s, srv := servidorPrueba(t, lmsOK(false))
	culqiFalso(t, s, cargoOK)
	code, m := pagar(t, srv, datosPago(tokenTarjeta), origenOK)
	if code != 200 || m["inscrito"] != true || m["cuenta_nueva"] != false {
		t.Fatalf("respuesta %d %v", code, m)
	}
	if _, hay := m["enlace"]; hay {
		t.Fatal("con una cuenta que ya existía la página no debe recibir el enlace de acceso")
	}
	if s.sols[0].Enlace == "" {
		t.Fatal("el enlace debe quedar guardado para el panel")
	}
}

func TestPago3DSPideAutenticarYLuegoCobra(t *testing.T) {
	s, srv := servidorPrueba(t, lmsOK(true))
	culqiFalso(t, s, func(b map[string]any) (int, map[string]any) {
		a, _ := b["authentication_3DS"].(map[string]any)
		if a == nil {
			return 200, map[string]any{"action_code": "REVIEW", "user_message": "El usuario necesita autenticarse"}
		}
		if a["eci"] != "05" || a["cavv"] != "AAAB" || a["otro"] != nil {
			return 400, map[string]any{"user_message": "3DS mal reenviado"}
		}
		return cargoOK(b)
	})
	code, m := pagar(t, srv, datosPago(tokenTarjeta), origenOK)
	if code != 200 || m["necesita_3ds"] != true || len(s.sols) != 0 {
		t.Fatalf("primer intento %d %v", code, m)
	}
	d := datosPago(tokenTarjeta)
	d["auth3ds"] = map[string]string{"eci": "05", "cavv": "AAAB", "xid": "x1", "otro": "no se reenvía"}
	code, m = pagar(t, srv, d, origenOK)
	if code != 200 || m["inscrito"] != true {
		t.Fatalf("con 3DS %d %v", code, m)
	}
}

func TestPagoRechazadoMuestraMensajeDeCulqi(t *testing.T) {
	s, srv := servidorPrueba(t, lmsOK(true))
	culqiFalso(t, s, func(map[string]any) (int, map[string]any) {
		return 402, map[string]any{"object": "error", "type": "card_error", "user_message": "Tu tarjeta no tiene fondos suficientes.", "merchant_message": "insufficient_funds"}
	})
	code, m := pagar(t, srv, datosPago(tokenTarjeta), origenOK)
	if code != 402 || m["error"] != "Tu tarjeta no tiene fondos suficientes." || len(s.sols) != 0 {
		t.Fatalf("respuesta %d %v", code, m)
	}
}

func TestPagoConMontoQueNoCuadraNoInscribe(t *testing.T) {
	s, srv := servidorPrueba(t, lmsOK(true))
	culqiFalso(t, s, func(b map[string]any) (int, map[string]any) {
		return 201, map[string]any{"object": "charge", "id": "chr_test_0123456789abcdef", "amount": 100, "currency_code": "PEN"}
	})
	code, _ := pagar(t, srv, datosPago(tokenTarjeta), origenOK)
	if code != 502 || len(s.sols) != 0 {
		t.Fatalf("respuesta %d, solicitudes %d", code, len(s.sols))
	}
}

func TestPagoMismoTokenNoCobraDosVeces(t *testing.T) {
	s, srv := servidorPrueba(t, lmsOK(true))
	n := culqiFalso(t, s, cargoOK)
	pagar(t, srv, datosPago(tokenTarjeta), origenOK)
	code, m := pagar(t, srv, datosPago(tokenTarjeta), origenOK)
	if code != 200 || m["inscrito"] != true || n.Load() != 1 || len(s.sols) != 1 {
		t.Fatalf("respuesta %d %v, llamadas a Culqi %d, solicitudes %d", code, m, n.Load(), len(s.sols))
	}
	if _, hay := m["enlace"]; hay {
		t.Fatal("al repetir un token ya cobrado no se vuelve a entregar el enlace")
	}
}

func TestPagoSinLMSQuedaPendienteConElCargo(t *testing.T) {
	s, srv := servidorPrueba(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) })
	culqiFalso(t, s, cargoOK)
	code, m := pagar(t, srv, datosPago(tokenTarjeta), origenOK)
	if code != 200 || m["pagado"] != true || m["inscrito"] != false {
		t.Fatalf("respuesta %d %v", code, m)
	}
	if s.sols[0].Estado != "pendiente" || !strings.Contains(s.sols[0].Nota, "chr_test_0123456789abcdef") {
		t.Fatalf("solicitud: %+v", s.sols[0])
	}
}

func TestPagoValidaAntesDeCobrar(t *testing.T) {
	s, srv := servidorPrueba(t, lmsOK(true))
	if code, _ := pagar(t, srv, datosPago(tokenTarjeta), origenOK); code != 404 {
		t.Fatalf("sin Culqi configurado: %d", code)
	}
	n := culqiFalso(t, s, cargoOK)
	casos := []struct {
		nombre string
		cambio func(map[string]any)
		origen string
		code   int
	}{
		{"otro origen", func(map[string]any) {}, "https://otro.sitio", 403},
		{"token inventado", func(d map[string]any) { d["token"] = "tkn_test_corto" }, origenOK, 400},
		{"token live en modo prueba", func(d map[string]any) { d["token"] = "tkn_live_AbCdEfGhIjKlMnOp" }, origenOK, 400},
		{"dos cursos", func(d map[string]any) { d["cursos"] = []string{s.cfg.Cursos[0].ID, s.cfg.Cursos[1].ID} }, origenOK, 400},
		{"sin apellido", func(d map[string]any) { d["nombre"] = "Ana" }, origenOK, 400},
		{"correo malo", func(d map[string]any) { d["email"] = "ana@" }, origenOK, 400},
	}
	for _, c := range casos {
		d := datosPago(tokenTarjeta)
		c.cambio(d)
		if code, m := pagar(t, srv, d, c.origen); code != c.code {
			t.Errorf("%s: %d %v", c.nombre, code, m)
		}
	}
	if n.Load() != 0 {
		t.Fatalf("Culqi recibió %d cargos con datos inválidos", n.Load())
	}
}

func TestCursosEntregaSoloLaLlavePublica(t *testing.T) {
	s, srv := servidorPrueba(t, lmsOK(true))
	culqiFalso(t, s, cargoOK)
	res, err := http.Get(srv.URL + "/api/cursos")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(b), `"culqi_publica":"pk_test_publicadeprueba1"`) || strings.Contains(string(b), "sk_test") {
		t.Fatalf("api/cursos: %s", b)
	}
	if !strings.Contains(string(b), `"precio_uno"`) {
		t.Fatal("api/cursos debe seguir trayendo la configuración")
	}
	r2, _ := http.Get(srv.URL + "/")
	r2.Body.Close()
	if !strings.Contains(r2.Header.Get("Content-Security-Policy"), "https://checkout.culqi.com") {
		t.Fatal("la portada necesita la CSP que permite el checkout de Culqi")
	}
}

func TestNuevoCulqiExigeLlavesDelMismoEntorno(t *testing.T) {
	if c, err := nuevoCulqi("", "", ""); c != nil || err != nil {
		t.Fatal("sin llaves: desactivado y sin error")
	}
	if _, err := nuevoCulqi("pk_test_a", "sk_live_b", ""); err == nil {
		t.Fatal("test con live debe fallar")
	}
	if _, err := nuevoCulqi("pk_test_a", "", ""); err == nil {
		t.Fatal("una sola llave debe fallar")
	}
}
