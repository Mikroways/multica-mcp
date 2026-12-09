package linking

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/Mikroways/multica-mcp/internal/keyring"
	"github.com/Mikroways/multica-mcp/internal/multica"
	"github.com/Mikroways/multica-mcp/internal/oauth"
	"github.com/Mikroways/multica-mcp/internal/store"
)

// invalidate marks the link as invalid and logs the reason.
// It does not delete the row: a new link can then revoke the old PAT.
// If the row changed (for example, a new link), it does not touch the new row.
func (s *Service) invalidate(ctx context.Context, l store.Link, reason string) error {
	err := s.st.SetStatusIf(ctx, l, store.StatusInvalid, s.cfg.Now())
	if errors.Is(err, store.ErrConflict) {
		return ErrLinkInvalid
	}
	if err != nil {
		return err
	}
	s.log.Warn("link invalidated", slog.String("sub", l.Subject), slog.String("reason", reason))
	return ErrLinkInvalid
}

// WithPAT runs fn with the PAT of the user (design §5.2).
//
// Before fn: it checks the status and the email HMAC, decrypts the PAT,
// re-encrypts a row with an old key, renews the PAT near its expiration
// and records the use. After fn: a 401 of Multica marks the link as
// invalid and returns ErrLinkInvalid. Other errors of fn return as they are.
func (s *Service) WithPAT(ctx context.Context, id oauth.Identity, fn func(ctx context.Context, pat string) error) error {
	l, err := s.st.Get(ctx, id.Issuer, id.Subject)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotLinked
	}
	if err != nil {
		return err
	}
	if l.Status != store.StatusActive {
		return ErrLinkInvalid
	}
	if !s.emailMatches(id, l) {
		return s.invalidate(ctx, l, "email_changed")
	}
	pat, err := s.open(l, ColumnPAT)
	if errors.Is(err, keyring.ErrUnknownKey) {
		// A rotation without a restart, or a rolling update: this process does
		// not have the key yet. The link is good; the configuration is not.
		s.log.Error("link not readable", slog.String("sub", l.Subject),
			slog.String("reason", "unknown_key"), slog.String("key_id", l.KeyID))
		return ErrKeyUnavailable
	}
	if err != nil {
		return s.invalidate(ctx, l, "undecryptable")
	}
	if l.KeyID != s.kr.ActiveID() {
		if n, err := s.recrypt(ctx, l); err == nil {
			l = n // the new version: invalidate must match it
		}
	}

	now := s.cfg.Now()
	if !l.PATExpiresAt.IsZero() && l.PATExpiresAt.Sub(now) < s.cfg.RenewWindow {
		exp, _, err := s.mc.RenewCurrentToken(ctx, pat)
		switch {
		case multica.StatusOf(err) == 401:
			return s.invalidate(ctx, l, "multica_401")
		case err != nil:
			s.log.Warn("PAT not renewed", slog.String("sub", id.Subject), slog.Int("multica_status", multica.StatusOf(err)))
		case !exp.Equal(l.PATExpiresAt):
			if err := s.st.SetPATExpiry(ctx, l.Issuer, l.Subject, exp, now); err != nil {
				return err
			}
			s.log.Info("PAT renewed", slog.String("sub", id.Subject))
		}
	}
	if now.Sub(l.LastUsedAt) >= touchInterval {
		if err := s.st.Touch(ctx, l.Issuer, l.Subject, now); err != nil {
			return err
		}
	}

	err = fn(ctx, pat)
	if multica.StatusOf(err) == 401 {
		return s.invalidate(ctx, l, "multica_401")
	}
	return err
}

// recrypt encrypts both columns of l again with the active key and returns
// the new version of the row. A failure is logged: the row still decrypts
// with its old key. A conflict (another process changed the row) returns
// store.ErrConflict.
func (s *Service) recrypt(ctx context.Context, l store.Link) (store.Link, error) {
	pat, err1 := s.open(l, ColumnPAT)
	patID, err2 := s.open(l, ColumnPATID)
	if err := errors.Join(err1, err2); err != nil {
		return l, err
	}
	n := l
	if err := s.seal(&n, pat, patID); err != nil {
		return l, err
	}
	err := s.st.Recrypt(ctx, l.Issuer, l.Subject, l.KeyID, n.KeyID, n.PATCiphertext, n.PATIDCiphertext, s.cfg.Now())
	if errors.Is(err, store.ErrConflict) {
		return l, err
	}
	if err != nil {
		s.log.Warn("link not re-encrypted", slog.String("sub", l.Subject))
		return l, err
	}
	return n, nil
}

// Unlink revokes the PAT in Multica and deletes the link (design §5.4).
// If Multica does not answer, or this process does not have the key of the
// row, the row stays: without it, the PAT would stay valid in Multica with
// no record in the MCP.
func (s *Service) Unlink(ctx context.Context, id oauth.Identity) error {
	l, err := s.st.Get(ctx, id.Issuer, id.Subject)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotLinked
	}
	if err != nil {
		return err
	}
	revoked, err := s.revokeStored(ctx, l)
	if err != nil {
		return err
	}
	if err := s.st.DeleteIf(ctx, l); errors.Is(err, store.ErrConflict) {
		// A new link was made while unlinking. Keep it: its PAT is valid.
		return fmt.Errorf("%w: the link changed", ErrUnavailable)
	} else if err != nil {
		return err
	}
	s.log.Info("account unlinked", slog.String("sub", l.Subject))
	if !revoked {
		return ErrPATNotRevoked
	}
	return nil
}

// revokeStored revokes the PAT of l with the PAT itself.
// It returns revoked = false, and no error, if the row does not decrypt with
// a known key: the row is bad and the caller deletes it.
// It returns ErrKeyUnavailable if the row uses a key that this process does
// not have: the caller keeps the row, so the PAT can be revoked later
// (security review B-1).
// A 401 means that the PAT is already not valid: that is a success.
func (s *Service) revokeStored(ctx context.Context, l store.Link) (revoked bool, err error) {
	pat, err1 := s.open(l, ColumnPAT)
	patID, err2 := s.open(l, ColumnPATID)
	if err := errors.Join(err1, err2); errors.Is(err, keyring.ErrUnknownKey) {
		s.log.Error("PAT not revoked", slog.String("sub", l.Subject),
			slog.String("reason", "unknown_key"), slog.String("key_id", l.KeyID))
		return false, ErrKeyUnavailable
	} else if err != nil {
		s.log.Warn("PAT not revoked", slog.String("sub", l.Subject), slog.String("reason", "undecryptable"))
		return false, nil
	}
	err = s.mc.RevokeToken(ctx, pat, patID)
	if err == nil || multica.StatusOf(err) == 401 {
		return true, nil
	}
	s.log.Warn("PAT not revoked", slog.String("sub", l.Subject), slog.Int("multica_status", multica.StatusOf(err)))
	return false, s.mapError(err)
}

// Cleanup removes the invalid links and the links not used for StaleAfter,
// and revokes their PATs (design §5.2). A link whose PAT cannot be revoked
// because Multica does not answer, or because this process does not have the
// key of the row, stays for the next run.
func (s *Service) Cleanup(ctx context.Context) (removed int, err error) {
	links, err := s.st.ListStale(ctx, s.cfg.Now().Add(-s.cfg.StaleAfter))
	if err != nil {
		return 0, err
	}
	failed := 0
	for _, l := range links {
		if _, err := s.revokeStored(ctx, l); err != nil {
			failed++
			continue
		}
		if err := s.st.DeleteIf(ctx, l); errors.Is(err, store.ErrConflict) {
			// The user linked again during the run: keep the new link.
			continue
		} else if err != nil {
			failed++
			continue
		}
		s.log.Info("link removed", slog.String("sub", l.Subject))
		removed++
	}
	if failed > 0 {
		return removed, fmt.Errorf("linking: %d links not removed", failed)
	}
	return removed, nil
}

// Rekey encrypts again with the active key every row that has another key.
// After a run without errors, the old keys can be deleted (design §6.2).
func (s *Service) Rekey(ctx context.Context) (updated int, err error) {
	links, err := s.st.ListNotKey(ctx, s.kr.ActiveID())
	if err != nil {
		return 0, err
	}
	failed := 0
	for _, l := range links {
		_, err := s.recrypt(ctx, l)
		if errors.Is(err, store.ErrConflict) {
			continue // another process changed the row; it is not counted
		}
		if err != nil {
			s.log.Warn("link not re-encrypted", slog.String("sub", l.Subject))
			failed++
			continue
		}
		updated++
	}
	if failed > 0 {
		return updated, fmt.Errorf("linking: %d links not re-encrypted", failed)
	}
	return updated, nil
}
