package main

// Pago en línea con Culqi (tarjeta o Yape), además del Yape con captura revisado a mano.
//
// El navegador abre el Checkout v4 de Culqi con la llave pública y recibe un token (tkn_… para tarjeta,
// ype_… para Yape). Lo manda a POST /api/pago junto con los datos del alumno. Este servicio calcula el monto
// (nunca lo toma del navegador), crea el cargo con la llave privada y, si el banco lo aprueba, inscribe al
// alumno en el LMS en el acto, sin pasar por el panel.
//
// Si el antifraude de Culqi pide autenticación 3DS, el cargo responde HTTP 200 con action_code REVIEW: la página
// corre Culqi3DS y vuelve a llamar con los parámetros 3DS. Si el LMS falla después de cobrar, la solicitud queda
// pendiente con el cargo anotado, para aprobarla desde el panel como siempre.
//
// El enlace de acceso solo se muestra en la página cuando la cuenta es nueva. Si el correo ya tenía cuenta, la
// página no lo muestra: pagar con el correo de otra persona no debe abrir su cuenta.
//
// Claves en el entorno: CULQI_PUBLIC_KEY y CULQI_SECRET_KEY (sin ellas, el pago en línea no aparece).
// CULQI_API cambia la URL de la API (pruebas). La llave privada nunca se imprime ni se manda al navegador.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

type culqiCfg struct {
	publica string
	secreta string
	api     string // https://api.culqi.com
	cliente *http.Client
}

// nuevoCulqi devuelve nil si faltan las llaves o no son del mismo entorno (test con test, live con live).
func nuevoCulqi(publica, secreta, api string) (*culqiCfg, error) {
	publica, secreta = strings.TrimSpace(publica), strings.TrimSpace(secreta)
	if publica == "" && secreta == "" {
		return nil, nil
	}
	modo := func(k, pre string) string {
		for _, m := range []string{"test", "live"} {
			if strings.HasPrefix(k, pre+m+"_") {
				return m
			}
		}
		return ""
	}
	mp, ms := modo(publica, "pk_"), modo(secreta, "sk_")
	if mp == "" || ms == "" || mp != ms {
		return nil, errors.New("CULQI_PUBLIC_KEY y CULQI_SECRET_KEY deben ser pk_/sk_ del mismo entorno (test o live)")
	}
	if api == "" {
		api = "https://api.culqi.com"
	}
	return &culqiCfg{publica: publica, secreta: secreta, api: strings.TrimRight(api, "/"), cliente: &http.Client{Timeout: 30 * time.Second}}, nil
}

func (c *culqiCfg) prueba() bool { return strings.HasPrefix(c.publica, "pk_test_") }

// tokenCulqi: tkn_test_XXXXXXXXXXXXXXXX o ype_live_XXXXXXXXXXXXXXXX (25 caracteres).
var tokenCulqi = regexp.MustCompile(`^(tkn|ype)_(test|live)_[A-Za-z0-9]{16}$`)

// cargo es lo que se lee de la respuesta de POST /v2/charges.
type cargo struct {
	Object       string `json:"object"`
	ID           string `json:"id"`
	Amount       int    `json:"amount"`
	CurrencyCode string `json:"currency_code"`
	ActionCode   string `json:"action_code"`
	UserMessage  string `json:"user_message"`
	MerchantMsg  string `json:"merchant_message"`
	Outcome      struct {
		Type        string `json:"type"`
		UserMessage string `json:"user_message"`
	} `json:"outcome"`
}

var errNecesita3DS = errors.New("necesita 3DS")

// errRechazo lleva el mensaje para el cliente que da Culqi (tarjeta rechazada, fondos insuficientes…).
type errRechazo struct{ msg string }

func (e *errRechazo) Error() string { return e.msg }

// cobrar crea el cargo. Devuelve el id del cargo, errNecesita3DS, un *errRechazo o un error de red.
func (c *culqiCfg) cobrar(ctx context.Context, cuerpo map[string]any, esperado int) (string, error) {
	b, _ := json.Marshal(cuerpo)
	req, _ := http.NewRequestWithContext(ctx, "POST", c.api+"/v2/charges", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.secreta)
	res, err := c.cliente.Do(req)
	if err != nil {
		return "", errors.New("culqi no respondió")
	}
	defer res.Body.Close()
	var out cargo
	_ = json.NewDecoder(io.LimitReader(res.Body, 1<<17)).Decode(&out)
	switch {
	case res.StatusCode == 201:
		if !strings.HasPrefix(out.ID, "chr_") || out.Amount != esperado || out.CurrencyCode != "PEN" {
			return "", fmt.Errorf("culqi devolvió un cargo que no cuadra (id %q, monto %d, moneda %q)", out.ID, out.Amount, out.CurrencyCode)
		}
		return out.ID, nil
	case res.StatusCode == 200 && out.ActionCode == "REVIEW":
		return "", errNecesita3DS
	case res.StatusCode >= 400 && res.StatusCode < 500:
		msg := out.UserMessage
		if msg == "" {
			msg = out.Outcome.UserMessage
		}
		if msg == "" {
			msg = "El pago no se aprobó. Revisa los datos o prueba con otro medio de pago."
		}
		log.Printf("culqi rechazó un cargo: %d %s", res.StatusCode, limpiar(out.MerchantMsg, 160))
		return "", &errRechazo{msg: msg}
	}
	return "", fmt.Errorf("culqi respondió %d", res.StatusCode)
}

// datosAlumno: lo que se valida igual en el formulario con captura y en el pago en línea.
type datosAlumno struct {
	nombre, email, telefono string
	cursos                  []string
	monto                   int
}

func (s *Servidor) validarDatos(nombre, email, telefono string, cursosIn []string) (datosAlumno, string) {
	d := datosAlumno{nombre: limpiar(nombre, 80), email: strings.ToLower(strings.TrimSpace(email))}
	tel, telOK := telefonoPeru(telefono)
	d.telefono = tel
	if len(strings.Fields(d.nombre)) < 2 {
		return d, "Escribe tu nombre completo: nombre y apellido."
	}
	if !correoValido(d.email) {
		return d, "El correo no es válido."
	}
	if !telOK {
		return d, "Escribe tu número de WhatsApp (9 dígitos, por ejemplo 987 654 321)."
	}
	for _, c := range cursosIn {
		if s.cfg.curso(c) == nil {
			return d, "Uno de los cursos elegidos no existe."
		}
		if !slices.Contains(d.cursos, c) {
			d.cursos = append(d.cursos, c)
		}
	}
	m, ok := s.cfg.precio(len(d.cursos))
	if !ok {
		return d, fmt.Sprintf("Elige 1 curso (S/ %d) o %d cursos (S/ %d).", s.cfg.PrecioUno, s.cfg.CursosPaquete, s.cfg.PrecioPaquete)
	}
	d.monto = m
	return d, ""
}

// campos3DS: los únicos parámetros 3DS que se reenvían a Culqi.
var campos3DS = []string{"eci", "xid", "cavv", "protocolVersion", "directoryServerTransactionId"}

// apiPago: POST /api/pago {nombre, email, telefono, cursos[], token, auth3ds?, dispositivo?, sitio}
func (s *Servidor) apiPago(w http.ResponseWriter, r *http.Request) {
	if s.culqi == nil {
		fallo(w, 404, "El pago en línea no está disponible.")
		return
	}
	if !s.mismoOrigen(r) {
		fallo(w, 403, "Paga desde la página de inscripción.")
		return
	}
	ip := ipCliente(r)
	if !s.limPago.permitir(ip, s.ahora()) {
		fallo(w, 429, "Hiciste varios intentos de pago. Espera una hora o escríbenos por WhatsApp.")
		return
	}
	var in struct {
		Nombre      string            `json:"nombre"`
		Email       string            `json:"email"`
		Telefono    string            `json:"telefono"`
		Cursos      []string          `json:"cursos"`
		Token       string            `json:"token"`
		Auth3DS     map[string]string `json:"auth3ds"`
		Dispositivo string            `json:"dispositivo"`
		Sitio       string            `json:"sitio"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in); err != nil {
		fallo(w, 400, "El envío llegó incompleto. Intenta de nuevo.")
		return
	}
	if in.Sitio != "" { // trampa para bots
		responder(w, 200, map[string]any{"ok": true})
		return
	}
	d, msg := s.validarDatos(in.Nombre, in.Email, in.Telefono, in.Cursos)
	if msg != "" {
		fallo(w, 400, msg)
		return
	}
	if !tokenCulqi.MatchString(in.Token) || strings.Contains(in.Token, "_test_") != s.culqi.prueba() {
		fallo(w, 400, "El pago no llegó bien. Vuelve a intentarlo.")
		return
	}

	// Un token se cobra una sola vez: si ya se cobró, se devuelve lo mismo; si se está cobrando, se espera.
	s.mu.Lock()
	for _, x := range s.sols {
		if x.Token == in.Token && x.Cargo != "" {
			res := s.resultadoPago(x, false)
			s.mu.Unlock()
			responder(w, 200, res)
			return
		}
	}
	if s.pagando == nil {
		s.pagando = map[string]bool{}
	}
	if s.pagando[in.Token] {
		s.mu.Unlock()
		fallo(w, 409, "Tu pago ya se está procesando. Espera unos segundos.")
		return
	}
	s.pagando[in.Token] = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.pagando, in.Token); s.mu.Unlock() }()

	nombres := strings.Fields(d.nombre)
	telLocal := strings.TrimPrefix(d.telefono, "51")
	antifraude := map[string]any{"first_name": nombres[0], "last_name": strings.Join(nombres[1:], " "), "phone_number": telLocal}
	if dv := limpiar(in.Dispositivo, 80); dv != "" {
		antifraude["device_finger_print_id"] = dv
	}
	cuerpo := map[string]any{
		"amount": d.monto * 100, "currency_code": "PEN", "email": d.email, "source_id": in.Token, "capture": true,
		"description":       fmt.Sprintf("JMD Learning · %d curso(s) web", len(d.cursos)),
		"antifraud_details": antifraude,
		"metadata":          map[string]string{"cursos": strings.Join(d.cursos, ","), "telefono": d.telefono},
	}
	if len(in.Auth3DS) > 0 {
		a := map[string]string{}
		for _, k := range campos3DS {
			if v := limpiar(in.Auth3DS[k], 120); v != "" {
				a[k] = v
			}
		}
		cuerpo["authentication_3DS"] = a
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	idCargo, err := s.culqi.cobrar(ctx, cuerpo, d.monto*100)
	var rech *errRechazo
	switch {
	case errors.Is(err, errNecesita3DS):
		log.Printf("pago: Culqi pide autenticación 3DS (S/ %d)", d.monto)
		responder(w, 200, map[string]any{"necesita_3ds": true})
		return
	case errors.As(err, &rech):
		fallo(w, 402, rech.msg)
		return
	case err != nil:
		log.Printf("pago: %v", err)
		fallo(w, 502, "No pudimos confirmar tu pago con Culqi. Si te llegó un cargo, escríbenos por WhatsApp y lo resolvemos.")
		return
	}

	metodo := "culqi-tarjeta"
	if strings.HasPrefix(in.Token, "ype_") {
		metodo = "culqi-yape"
	}
	sol := &Solicitud{ID: nuevoID(), Creada: s.ahora(), Nombre: d.nombre, Email: d.email, Telefono: d.telefono, Cursos: d.cursos,
		Monto: d.monto, IP: ip, Estado: "pendiente", Metodo: metodo, Cargo: idCargo, Token: in.Token,
		Nota: "Pagado con Culqi; inscribiendo en el LMS…"}
	s.mu.Lock()
	s.sols = append(s.sols, sol)
	if err := s.guardar(); err != nil {
		log.Printf("guardar: %v", err)
	}
	copia := *sol
	s.mu.Unlock()
	log.Printf("pago %s aprobado por Culqi (%s, S/ %d): solicitud %s", idCargo, metodo, d.monto, sol.ID)

	lctx, lcancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer lcancel()
	res, lerr := s.inscribirEnLMS(lctx, &copia)
	s.mu.Lock()
	defer s.mu.Unlock()
	sol = s.buscar(copia.ID)
	if sol == nil { // la borraron desde el panel mientras tanto
		responder(w, 200, map[string]any{"pagado": true, "inscrito": false, "cargo": idCargo})
		return
	}
	if lerr != nil {
		sol.Nota = "Pagado con Culqi (" + idCargo + "); falta inscribir: " + lerr.Error()
		_ = s.guardar()
		log.Printf("pago %s cobrado pero sin inscribir: %v", idCargo, lerr)
		responder(w, 200, s.resultadoPago(sol, false))
		return
	}
	sol.Estado, sol.Resuelta, sol.Enlace, sol.Vence, sol.CuentaNew, sol.Nota = "aprobada", s.ahora(), res.Enlace, res.Vence, res.Creado, ""
	if err := s.guardar(); err != nil {
		log.Printf("guardar: %v", err)
	}
	responder(w, 200, s.resultadoPago(sol, true))
}

// resultadoPago: lo que ve el alumno. El enlace va solo si la cuenta se creó en este mismo pago.
func (s *Servidor) resultadoPago(sol *Solicitud, recien bool) map[string]any {
	out := map[string]any{"pagado": true, "cargo": sol.Cargo, "monto": sol.Monto, "inscrito": sol.Estado == "aprobada"}
	if sol.Estado == "aprobada" {
		out["cuenta_nueva"] = sol.CuentaNew
		if sol.CuentaNew && recien {
			out["enlace"] = sol.Enlace
		}
	}
	return out
}
