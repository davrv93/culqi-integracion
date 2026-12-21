# Integración Culqi — inscripción con pago en línea

Servicio en Go que cobra con **Culqi** (tarjeta o Yape) y, si el pago se aprueba, inscribe al alumno en el LMS de JMD Learning en el acto. Es la página de inscripción `jmd-learn.online/inscripcion/`, separada aquí con su integración de Culqi.

## Cómo funciona

1. El navegador abre el **Checkout v4** de Culqi con la llave pública y recibe un token (`tkn_…` para tarjeta, `ype_…` para Yape).
2. La página manda el token a `POST /api/pago` junto con los datos del alumno.
3. El servidor calcula el monto: nunca lo toma del navegador. Luego crea el cargo con la llave privada.
4. Si el antifraude pide **3DS**, la página corre Culqi3DS y vuelve a llamar con esos parámetros.
5. Con el cargo aprobado, el servidor inscribe al alumno con `POST /api/v1/interno/inscripcion` del LMS.
   Si el LMS falla después de cobrar, la solicitud queda pendiente con el id del cargo, para aprobarla desde el panel.

Reglas de seguridad:

- Cada token se cobra una sola vez, aunque llegue dos veces.
- Un token de prueba no se acepta con llaves de producción, ni al revés.
- La llave privada nunca se imprime ni se manda al navegador.
- El enlace de acceso se muestra solo si la cuenta es nueva. Pagar con el correo de otra persona no abre su cuenta.

Sin llaves de Culqi, el pago en línea no aparece y queda el flujo anterior: Yape con captura, revisado a mano.

## Archivos

| Archivo | Qué hace |
|---|---|
| `culqi.go` | Cargo en Culqi, 3DS, un cobro por token, inscripción automática |
| `culqi_test.go` | Pruebas de la integración, contra un Culqi simulado |
| `main.go` | Servidor, catálogo de cursos, solicitudes y panel de administración |
| `codigos.go` | Códigos de descuento |
| `web/` | Página de inscripción (`index.html`) y panel (`admin.html`) |
| `local/lms_falso.py` | LMS simulado para probar en local |
| `config.json` | Cursos, grupos y precios |

## Variables de entorno

| Variable | Uso |
|---|---|
| `CULQI_PUBLIC_KEY` | Llave pública `pk_test_…` o `pk_live_…` |
| `CULQI_SECRET_KEY` | Llave privada `sk_test_…` o `sk_live_…` (del mismo entorno que la pública) |
| `CULQI_API` | Opcional: otra URL de la API, para pruebas |
| `LMS_URL`, `LMS_INTERNO_CLAVE` | LMS donde se inscribe al alumno |
| `ADMIN_CLAVE` | Clave del panel de administración |
| `DATOS`, `PORT`, `ORIGENES` | Carpeta de datos, puerto y orígenes permitidos |

Las llaves **no van en el repo**. Guárdalas en `~/.config/culqi/test.env` con permisos `600`:

```
CULQI_PUBLIC_KEY=pk_test_...
CULQI_SECRET_KEY=sk_test_...
```

## Probar

```bash
go test ./...          # 24 pruebas, no llaman a Culqi
./probar-local.sh      # http://127.0.0.1:18978/ con llaves de prueba y LMS simulado
```

Datos de prueba de Culqi:

- Tarjeta: `4111 1111 1111 1111`, cualquier fecha futura y CVV.
- Tarjeta con 3DS: `4456 5300 0000 1005`, `07/30`, CVV `111`, correo `review@culqi.com`.
- Yape: `900 000 001` con cualquier código de 6 dígitos.

## Antes de pasar a producción

- Renueva la llave privada en CulqiPanel («Renovar»): la de prueba se pegó una vez en un chat.
- Usa llaves `pk_live_` y `sk_live_` solo en el entorno del servidor, nunca en archivos del repo.
