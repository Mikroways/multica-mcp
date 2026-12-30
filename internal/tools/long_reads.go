package tools

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Long reads: buscar_issues with a date, historial_ejecuciones, uso_personas,
// actividad_runtime, uso_runtime and resumen_workspace. One call makes many
// reads of Multica, or a large one (the usage by day), and keeps the results in memory until it
// answers. Many at a time can use all the memory of the container, and then
// the service stops for all the users. The limits are per replica.
const (
	maxLongReadsPerUser = 2
	maxLongReads        = 8
	// defaultLongReadBudget is the most time that a call keeps its place. If
	// the client goes away without a cancellation, the call goes on: without
	// this limit it could keep the place for many minutes.
	defaultLongReadBudget = 60 * time.Second
)

// There is no place for another long read: the user, or the replica, is at the
// limit. The user tries again: a call does not wait for a place.
var (
	errUserLongReads = errors.New("tools: too many long reads of the user")
	errAllLongReads  = errors.New("tools: too many long reads")
)

// longReadNotice goes in the description of the tools that are always a long
// read. buscar_issues has its own: it is a long read only with dates. The
// number is maxLongReadsPerUser.
const longReadNotice = "Es una lectura larga: no llames más de 2 lecturas largas a la vez. "

// longReads counts the long reads in progress. The zero value is ready.
type longReads struct {
	mu     sync.Mutex
	total  int
	byUser map[string]int // oauth.UserID -> long reads; no entry with 0
}

// start takes a place for user, or returns errUserLongReads or
// errAllLongReads. With the two limits reached, the error is the one of the
// user, who can do something about it. The caller calls done once, when the
// answer is ready.
func (l *longReads) start(user string) (done func(), err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byUser[user] >= maxLongReadsPerUser {
		return nil, errUserLongReads
	}
	if l.total >= maxLongReads {
		return nil, errAllLongReads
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
