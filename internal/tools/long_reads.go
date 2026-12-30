package tools

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Long reads: buscar_issues with a date, historial_ejecuciones, uso_personas,
// actividad_runtime, uso_runtime, resumen_workspace and ver_doc. One call makes
// many reads of Multica, or a large one (the usage by day, a doc), and keeps
// the results in memory until it answers. Many at a time can use all the memory of the container, and then
// the service stops for all the users. The limits are per replica.
const (
	maxLongReadsPerUser = 2
	maxLongReads        = 8
	// defaultLongReadBudget is the most time that a call keeps its place. If
	// the client goes away without a cancellation, the call goes on: without
	// this limit it could keep the place for many minutes.
	defaultLongReadBudget = 60 * time.Second
)

// errLongReads means that there is no place for another long read. The user
// tries again: a call does not wait for a place.
var errLongReads = errors.New("tools: too many long reads")

// longReads counts the long reads in progress. The zero value is ready.
type longReads struct {
	mu     sync.Mutex
	total  int
	byUser map[string]int // oauth.UserID -> long reads; no entry with 0
}

// start takes a place for user, or returns errLongReads. The caller calls
// done once, when the answer is ready.
func (l *longReads) start(user string) (done func(), err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= maxLongReads || l.byUser[user] >= maxLongReadsPerUser {
		return nil, errLongReads
	}
	if l.byUser == nil {
		l.byUser = map[string]int{}
	}
	l.total++
	l.byUser[user]++
	return func() { l.end(user) }, nil
}

func (l *longReads) end(user string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total--
	if l.byUser[user]--; l.byUser[user] == 0 {
		delete(l.byUser, user)
	}
}

// longReadTimeout is the error of a long read that took too long. The text is
// for the user.
type longReadTimeout struct{ text string }

func (e *longReadTimeout) Error() string { return "tools: long read timeout" }

var (
	errSearchTime = &longReadTimeout{"La búsqueda tardó más de un minuto y la corté. Probá con un texto más preciso o con un proyecto."}
	errRunsTime   = &longReadTimeout{"La lectura tardó más de un minuto y la corté. Pedí un rango más corto o un solo agente."}
	// errDaysTime is the one of uso_runtime, actividad_runtime and
	// resumen_workspace.
	errDaysTime  = &longReadTimeout{"La lectura tardó más de un minuto y la corté. Pedí menos días."}
	errDocTime   = &longReadTimeout{"La lectura tardó más de un minuto y la corté. Probá en un rato."}
	errUsageTime = &longReadTimeout{"La lectura tardó más de un minuto y la corté. Pedí un rango más corto o más reciente."}
)

// longRead runs read with a place and a time limit. After the limit the error
// is timeout, also if read has an answer: a read of Multica that did not end
// can leave a part of the answer out.
func (h *handlers) longRead(ctx context.Context, c *call, timeout *longReadTimeout,
	read func(context.Context) (*mcp.CallToolResult, error)) (*mcp.CallToolResult, error) {
	done, err := h.long.start(c.user())
	if err != nil {
		return nil, err
	}
	defer done()
	ctx, cancel := context.WithTimeoutCause(ctx, h.longReadBudget, timeout)
	defer cancel()
	res, err := read(ctx)
	if context.Cause(ctx) == error(timeout) {
		return nil, timeout
	}
	return res, err
}
