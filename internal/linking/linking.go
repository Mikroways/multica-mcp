// Package linking links the Keycloak user with the Multica account (design §5).
//
// The flow is a login by code. The email comes only from the Keycloak token
// (oauth.Identity), never from a parameter. The Multica JWT lives only in
// memory during ConfirmCode. The PAT and its ID are stored encrypted and
// bound to the Keycloak issuer and subject.
//
// The service never logs a JWT, a PAT, a PAT ID, a code or an email.
// It logs the Keycloak subject, the event and a fixed reason.
package linking

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Mikroways/multica-mcp/internal/keyring"
	"github.com/Mikroways/multica-mcp/internal/multica"
	"github.com/Mikroways/multica-mcp/internal/oauth"
	"github.com/Mikroways/multica-mcp/internal/store"
)

// Column names in the AAD of the ciphertexts.
const (
	ColumnPAT   = "pat_ciphertext"
	ColumnPATID = "pat_id_ciphertext"
)

// Errors of the service. The tools translate them to short messages.
var (
	ErrBadCodeFormat = errors.New("linking: the code must have 6 digits")
	ErrWrongCode     = errors.New("linking: wrong or expired code")
	ErrRateLimited   = errors.New("linking: too many codes")
	ErrNoAccount     = errors.New("linking: Multica rejected the email")
	ErrNoAccess      = errors.New("linking: no access to Multica")
	ErrNotLinked     = errors.New("linking: account not linked")
	ErrLinkInvalid   = errors.New("linking: link not valid")
	ErrUnavailable   = errors.New("linking: Multica unavailable")
	ErrPATNotRevoked = errors.New("linking: link removed, PAT not revoked")
	// ErrKeyUnavailable: the row uses an encryption key that this process does
	// not have. It is a configuration fault: the link stays active.
	ErrKeyUnavailable = errors.New("linking: encryption key not available")
)

// RateLimitError is ErrRateLimited with the time to wait.
type RateLimitError struct{ RetryAfter time.Duration }

func (e *RateLimitError) Error() string        { return ErrRateLimited.Error() }
func (e *RateLimitError) Is(target error) bool { return target == ErrRateLimited }

// Multica is the part of the Multica API that the service uses.
type Multica interface {
	SendCode(ctx context.Context, email string) error
	VerifyCode(ctx context.Context, email, code string) (string, error)
	CreateToken(ctx context.Context, bearer, name string, days int) (multica.Token, error)
	RevokeToken(ctx context.Context, bearer, id string) error
	RenewCurrentToken(ctx context.Context, pat string) (time.Time, bool, error)
	Me(ctx context.Context, bearer string) (multica.User, error)
	ListWorkspaces(ctx context.Context, bearer string) ([]multica.Workspace, error)
}

// Config holds the values of design §5.
type Config struct {
	PATName         string        // name of the PAT in Multica
	PATDays         int           // life of a new PAT
	RenewWindow     time.Duration // renew the PAT when less than this is left
	StaleAfter      time.Duration // Cleanup removes links not used for this time
	PerUserInterval time.Duration // one send-code per user in this interval
	GlobalPerMinute int           // send-code calls per minute in total
	// Limits of verify-code (security review B-3). Multica allows 20 per
	// minute per IP, and all the users of the MCP share the IP.
	ConfirmPerUserPerMinute int // verify-code calls per user per minute
	ConfirmGlobalPerMinute  int // verify-code calls per minute in total
	Now                     func() time.Time
}

// DefaultConfig returns the values of the design.
func DefaultConfig() Config {
	return Config{
		PATName: "Multica MCP", PATDays: 90, RenewWindow: 7 * 24 * time.Hour,
		StaleAfter: 90 * 24 * time.Hour, PerUserInterval: 60 * time.Second, GlobalPerMinute: 4,
		ConfirmPerUserPerMinute: 3, ConfirmGlobalPerMinute: 15,
		Now: time.Now,
	}
}

// touchInterval limits the writes of last_used_at.
const touchInterval = time.Hour

// Service links accounts and gives the PAT to the tools.
type Service struct {
	st    *store.Store
	kr    *keyring.Keyring
	mac   *keyring.MAC
	mc    Multica
	log   *slog.Logger
	cfg   Config
	limit *limiter // send-code
	check *limiter // verify-code
}

// New returns the service.
func New(st *store.Store, kr *keyring.Keyring, emailMAC *keyring.MAC, mc Multica, log *slog.Logger, cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{st: st, kr: kr, mac: emailMAC, mc: mc, log: log, cfg: cfg,
		limit: newLimiter(cfg.Now, 1, cfg.PerUserInterval, cfg.GlobalPerMinute),
		check: newLimiter(cfg.Now, cfg.ConfirmPerUserPerMinute, time.Minute, cfg.ConfirmGlobalPerMinute)}
}

// State of the link of a user.
type State int

const (
	StateUnlinked State = iota
	StateActive
	StateInvalid
)

// Status returns the state of the link of the user.
func (s *Service) Status(ctx context.Context, id oauth.Identity) (State, error) {
	l, err := s.st.Get(ctx, id.Issuer, id.Subject)
	if errors.Is(err, store.ErrNotFound) {
		return StateUnlinked, nil
	}
	if err != nil {
		return StateUnlinked, err
	}
	if l.Status != store.StatusActive || !s.emailMatches(id, l) {
		return StateInvalid, nil
	}
	return StateActive, nil
}

func (s *Service) emailMatches(id oauth.Identity, l store.Link) bool {
	return s.mac.Equal(keyring.NormalizeEmail(id.Email), l.EmailHMAC)
}

// StartLink sends a login code to the email of the token (design §5.1).
// It returns alreadyLinked = true, and sends nothing, if the link is valid.
func (s *Service) StartLink(ctx context.Context, id oauth.Identity) (alreadyLinked bool, err error) {
	st, err := s.Status(ctx, id)
	if err != nil {
		return false, err
	}
	if st == StateActive {
		return true, nil
	}
	if id.Email == "" {
		return false, ErrNoAccess
	}
	if wait := s.limit.allow(oauth.UserID(id.Issuer, id.Subject)); wait > 0 {
		s.log.Info("send code limited", slog.String("sub", id.Subject))
		return false, &RateLimitError{RetryAfter: wait}
	}
	if err := s.mc.SendCode(ctx, id.Email); err != nil {
		return false, s.mapSendError(err)
	}
	s.log.Info("code sent", slog.String("sub", id.Subject))
	return false, nil
}

func (s *Service) mapSendError(err error) error {
	var ae *multica.APIError
	switch {
	case errors.As(err, &ae) && ae.Status == 429:
		wait := ae.RetryAfter
		if wait <= 0 {
			wait = time.Minute
		}
		return &RateLimitError{RetryAfter: wait}
	case multica.StatusOf(err) == 403:
		return ErrNoAccount
	default:
		return s.mapError(err)
	}
}

// mapError turns a Multica error into an error of this package.
func (s *Service) mapError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if multica.IsUnavailable(err) || multica.StatusOf(err) == 0 {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return err
}

// normalizeCode removes the spaces, dashes and dots of a spoken code.
func normalizeCode(code string) (string, bool) {
	var b strings.Builder
	for _, r := range code {
		switch {
		case r == ' ' || r == '-' || r == '.' || r == '\t':
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			return "", false
		}
	}
	out := b.String()
	return out, len(out) == 6
}

// ConfirmCode exchanges the code for a PAT and stores the link (design §5.1).
func (s *Service) ConfirmCode(ctx context.Context, id oauth.Identity, code string) error {
	code, ok := normalizeCode(code)
	if !ok {
		return ErrBadCodeFormat
	}
	if id.Email == "" {
		return ErrNoAccess
	}
	if wait := s.check.allow(oauth.UserID(id.Issuer, id.Subject)); wait > 0 {
		s.log.Info("verify code limited", slog.String("sub", id.Subject))
		return &RateLimitError{RetryAfter: wait}
	}
	jwt, err := s.mc.VerifyCode(ctx, id.Email, code)
	if err != nil {
		switch multica.StatusOf(err) {
		case 400:
			return ErrWrongCode
		case 429, 403:
			return s.mapSendError(err)
		}
		return s.mapError(err)
	}
	// From here, jwt is only in memory. It is never stored or logged.
	tok, err := s.mc.CreateToken(ctx, jwt, s.cfg.PATName, s.cfg.PATDays)
	if err != nil {
		return s.mapError(err)
	}
	reject := func(reason string, err error, attrs ...any) error {
		s.revoke(ctx, id, jwt, tok.ID, "rejected_pat")
		s.log.Warn("link rejected", append([]any{slog.String("sub", id.Subject), slog.String("reason", reason)}, attrs...)...)
		return err
	}
	me, err := s.mc.Me(ctx, tok.Secret)
	if err != nil {
		return reject("me_failed", s.mapError(err))
	}
	if keyring.NormalizeEmail(me.Email) != keyring.NormalizeEmail(id.Email) {
		return reject("email_mismatch", ErrNoAccess)
	}
	ws, err := s.mc.ListWorkspaces(ctx, tok.Secret)
	if err != nil {
		return reject("workspaces_failed", s.mapError(err))
	}
	if len(ws) == 0 {
		return reject("no_workspaces", ErrNoAccess)
	}

	// Revoke the PAT of the previous link with the new JWT (design §5.1, step 8).
	defaultWS := ""
	if len(ws) == 1 {
		defaultWS = ws[0].ID
	}
	if old, err := s.st.Get(ctx, id.Issuer, id.Subject); err == nil {
		oldID, err := s.open(old, ColumnPATID)
		switch {
		case errors.Is(err, keyring.ErrUnknownKey):
			// Security review N-d: only the missing key can read the previous
			// PAT. Keep the row, so the PAT can be revoked when the key is back.
			return reject("key_unavailable", ErrKeyUnavailable, slog.String("key_id", old.KeyID))
		case err != nil:
			s.log.Warn("previous PAT not revoked", slog.String("sub", id.Subject), slog.String("reason", "undecryptable"))
		default:
			s.revoke(ctx, id, jwt, oldID, "previous_pat")
		}
		if defaultWS == "" {
			defaultWS = old.DefaultWorkspaceID
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return reject("store_failed", err)
	}

	now := s.cfg.Now()
	l := store.Link{
		Issuer: id.Issuer, Subject: id.Subject,
		EmailHMAC: s.mac.Sum(keyring.NormalizeEmail(id.Email)), Status: store.StatusActive,
		MulticaUserID: me.ID, PATExpiresAt: tok.ExpiresAt, DefaultWorkspaceID: defaultWS,
		CreatedAt: now, UpdatedAt: now, LastUsedAt: now,
	}
	if err := s.seal(&l, tok.Secret, tok.ID); err != nil {
		return reject("encrypt_failed", err)
	}
	if err := s.st.Put(ctx, l); err != nil {
		return reject("store_failed", err)
	}
	s.log.Info("account linked", slog.String("sub", id.Subject))
	return nil
}

// revokeTimeout limits a revocation that runs after the request was cancelled.
const revokeTimeout = 10 * time.Second

// revoke revokes the PAT with tokenID. A failure is logged, not returned.
// It does not stop when ctx is cancelled: a client that closes the connection
// must not leave a valid PAT in Multica (final review I2).
func (s *Service) revoke(ctx context.Context, id oauth.Identity, bearer, tokenID, what string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), revokeTimeout)
	defer cancel()
	if err := s.mc.RevokeToken(ctx, bearer, tokenID); err != nil {
		s.log.Warn("PAT not revoked", slog.String("sub", id.Subject), slog.String("pat", what),
			slog.Int("multica_status", multica.StatusOf(err)))
	}
}

func aad(l store.Link, column string) keyring.AAD {
	return keyring.AAD{Issuer: l.Issuer, Subject: l.Subject, Column: column}
}

// seal encrypts the PAT and its ID into l with the active key.
func (s *Service) seal(l *store.Link, pat, patID string) error {
	k1, ct1, err := s.kr.Seal(aad(*l, ColumnPAT), []byte(pat))
	if err != nil {
		return err
	}
	k2, ct2, err := s.kr.Seal(aad(*l, ColumnPATID), []byte(patID))
	if err != nil {
		return err
	}
	if k1 != k2 {
		return errors.New("linking: the active key changed")
	}
	l.KeyID, l.PATCiphertext, l.PATIDCiphertext = k1, ct1, ct2
	return nil
}

// open decrypts one column of l.
func (s *Service) open(l store.Link, column string) (string, error) {
	ct := l.PATCiphertext
	if column == ColumnPATID {
		ct = l.PATIDCiphertext
	}
	b, err := s.kr.Open(l.KeyID, aad(l, column), ct)
	return string(b), err
}

// Multica returns the Multica client, for the tools that run inside WithPAT.
func (s *Service) Multica() Multica { return s.mc }
