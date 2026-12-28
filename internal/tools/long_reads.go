package tools

import (
	"errors"
	"sync"
)

// Long reads: buscar_issues with a date and historial_ejecuciones. One call
// makes many reads of Multica and keeps the results in memory until it
// answers. Many at a time can use all the memory of the container, and then
// the service stops for all the users. The limits are per replica.
const (
	maxLongReadsPerUser = 2
	maxLongReads        = 8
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
