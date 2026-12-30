package tools

import (
	"strings"
	"time"
)

// Date filter of listar_issues, contar_issues and buscar_issues. Multica v0.14.3 filters the
// issue table by one date field per query, with both ends:
// start <= field < end (server/internal/handler/issue_table_query.go:848-864).

// Ends of an open range. They are fixed, so the same filter gives the same
// query: a cursor of Multica is bound to its query.
var (
	openStart = time.Unix(0, 0).UTC()
	openEnd   = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
)

// dateExample is the example of a date in the messages.
const dateExample = "2026-12-07T00:00:00-03:00"

// dateRange is a date filter. A zero field is no filter.
type dateRange struct {
	field            string // updated_at or created_at
	start, end       time.Time
	hasStart, hasEnd bool
}

// DateInput holds the date parameters of listar_issues, contar_issues and buscar_issues.
type DateInput struct {
	Fecha string `json:"fecha,omitempty" jsonschema:"Qué fecha filtran desde y hasta: actualizado (por defecto) o creado. Una sola por consulta."`
	Desde string `json:"desde,omitempty" jsonschema:"Desde esta fecha y hora, incluida. RFC 3339 con zona, por ejemplo 2026-12-07T00:00:00-03:00."`
	Hasta string `json:"hasta,omitempty" jsonschema:"Hasta esta fecha y hora, sin incluirla. RFC 3339 con zona, por ejemplo 2026-12-14T00:00:00-03:00."`
}

var dateFields = map[string]string{
	"actualizado": "updated_at", "actualizados": "updated_at", "actualizacion": "updated_at",
	"modificado": "updated_at", "modificados": "updated_at", "updated": "updated_at", "updated_at": "updated_at",
	"creado": "created_at", "creados": "created_at", "creacion": "created_at",
	"created": "created_at", "created_at": "created_at",
}

// given tells whether the user gave a date, valid or not.
func (in DateInput) given() bool {
	return strings.TrimSpace(in.Desde) != "" || strings.TrimSpace(in.Hasta) != ""
}

// parse returns the date filter, or an ask with the problem.
func (in DateInput) parse() (dateRange, error) {
	var r dateRange
	field := "updated_at"
	if k := fold(in.Fecha); k != "" {
		f, ok := dateFields[k]
		switch {
		case ok:
			field = f
		case strings.Contains(k, "actualiz") && strings.Contains(k, "crea"),
			k == "ambos" || k == "ambas" || k == "las dos" || k == "los dos":
			return r, question("Multica filtra por una sola fecha por consulta: actualizado o creado. Pedí una por vez.", nil)
		default:
			return r, question("No conozco esa fecha. Usá actualizado o creado.", nil)
		}
	}
	desde, hasta := strings.TrimSpace(in.Desde), strings.TrimSpace(in.Hasta)
	if desde == "" && hasta == "" {
		if strings.TrimSpace(in.Fecha) != "" {
			return r, question("Decí desde cuándo, hasta cuándo o las dos.", nil)
		}
		return r, nil
	}
	r.field, r.start, r.end = field, openStart, openEnd
	if desde != "" {
		t, err := time.Parse(time.RFC3339Nano, desde)
		if err != nil {
			return r, question("La fecha desde no es válida. Usá RFC 3339 con zona, por ejemplo "+dateExample+".", nil)
		}
		r.start, r.hasStart = t.UTC(), true
	}
	if hasta != "" {
		t, err := time.Parse(time.RFC3339Nano, hasta)
		if err != nil {
			return r, question("La fecha hasta no es válida. Usá RFC 3339 con zona, por ejemplo "+dateExample+".", nil)
		}
		r.end, r.hasEnd = t.UTC(), true
	}
	if !r.start.Before(r.end) {
		return r, question("La fecha desde tiene que ser anterior a hasta.", nil)
	}
	return r, nil
}

func (r dateRange) set() bool { return r.field != "" }

// word is the name of the field for the output: actualizado or creado.
func (r dateRange) word() string {
	if r.field == "created_at" {
		return "creado"
	}
	return "actualizado"
}

// label is the text of the filter after the count, for example
// " actualizados entre 2026-12-07 00:00 UTC y 2026-12-14 00:00 UTC".
// It is "" without filter.
func (r dateRange) label(plural bool) string {
	if !r.set() {
		return ""
	}
	w := r.word()
	if plural {
		w += "s"
	}
	switch {
	case r.hasStart && r.hasEnd:
		return " " + w + " entre " + voiceTime(r.start) + " y " + voiceTime(r.end)
	case r.hasStart:
		return " " + w + " desde " + voiceTime(r.start)
	default:
		return " " + w + " hasta " + voiceTime(r.end)
	}
}

// key identifies the filter in a cursor.
func (r dateRange) key() string {
	if !r.set() {
		return ""
	}
	return r.field + "|" + r.start.Format(time.RFC3339Nano) + "|" + r.end.Format(time.RFC3339Nano)
}

// voiceTime is a time in the text: UTC, to the minute.
func voiceTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04") + " UTC" }

// rfc3339 is a time in the structured output, or "" for the zero time.
func rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
