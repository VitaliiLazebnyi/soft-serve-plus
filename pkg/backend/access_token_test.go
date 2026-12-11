package backend

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/charmbracelet/soft-serve/pkg/proto"
)

// TestDeleteAccessTokenOtherUser verifies that deleting another user's token
// fails exactly like deleting a missing one and leaves the token in place.
func TestDeleteAccessTokenOtherUser(t *testing.T) {
	t.Parallel()
	be, _ := newTestBackend(t)
	ctx := context.Background()

	owner, err := be.CreateUser(ctx, "owner", proto.UserOptions{})
	if err != nil {
		t.Fatal(err)
	}
	other, err := be.CreateUser(ctx, "other", proto.UserOptions{})
	if err != nil {
		t.Fatal(err)
	}

	_, err = be.CreateAccessToken(ctx, owner, "t", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := be.ListAccessTokens(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(tokens); got != 1 {
		t.Fatalf("len(tokens) = %v, want %v", got, 1)
	}
	id := tokens[0].ID

	err = be.DeleteAccessToken(ctx, other, id)
	if !errors.Is(err, proto.ErrTokenNotFound) {
		t.Fatal("not true: errors.Is(err, proto.ErrTokenNotFound)")
	}
	err = be.DeleteAccessToken(ctx, other, id+1000)
	if !errors.Is(err, proto.ErrTokenNotFound) {
		t.Fatal("not true: errors.Is(err, proto.ErrTokenNotFound)")
	}

	tokens, err = be.ListAccessTokens(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(tokens); got != 1 {
		t.Fatalf("len(tokens) = %v, want %v", got, 1)
	}

	if err := be.DeleteAccessToken(ctx, owner, id); err != nil {
		t.Fatal(err)
	}
	err = be.DeleteAccessToken(ctx, owner, id)
	if !errors.Is(err, proto.ErrTokenNotFound) {
		t.Fatal("not true: errors.Is(err, proto.ErrTokenNotFound)")
	}
}

// TestCreateAccessTokenCap verifies that a user cannot have more than
// MaxAccessTokensPerUser unexpired tokens, that creating a token deletes the
// user's expired ones so they cannot pile up, and that the cap is per user.
func TestCreateAccessTokenCap(t *testing.T) {
	t.Parallel()
	be, _ := newTestBackend(t)
	ctx := context.Background()

	user, err := be.CreateUser(ctx, "capped", proto.UserOptions{})
	if err != nil {
		t.Fatal(err)
	}
	other, err := be.CreateUser(ctx, "uncapped", proto.UserOptions{})
	if err != nil {
		t.Fatal(err)
	}

	// Expired tokens are pruned by the next create, so a loop of them
	// leaves no rows behind and never fills the cap.
	for range proto.MaxAccessTokensPerUser + 5 {
		if _, err := be.CreateAccessToken(ctx, user, "old", time.Now().Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if tokens, err := be.ListAccessTokens(ctx, user); err != nil {
		t.Fatal(err)
	} else if len(tokens) > 1 {
		t.Fatalf("len(tokens) = %d after creating expired tokens, want them pruned", len(tokens))
	}
	for i := range proto.MaxAccessTokensPerUser {
		if _, err := be.CreateAccessToken(ctx, user, "t", time.Time{}); err != nil {
			t.Fatalf("token %d: %v", i+1, err)
		}
	}

	_, err = be.CreateAccessToken(ctx, user, "one too many", time.Time{})
	if !errors.Is(err, proto.ErrTooManyTokens) {
		t.Fatalf("err = %v, want ErrTooManyTokens", err)
	}
	if _, err := be.CreateAccessToken(ctx, user, "one too many", time.Now().Add(time.Hour)); !errors.Is(err, proto.ErrTooManyTokens) {
		t.Fatalf("expiring token: err = %v, want ErrTooManyTokens", err)
	}
	tokens, err := be.ListAccessTokens(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := len(tokens), proto.MaxAccessTokensPerUser; got != want {
		t.Fatalf("len(tokens) = %d, want %d: the refused create must roll back", got, want)
	}

	// Another user is unaffected.
	if _, err := be.CreateAccessToken(ctx, other, "t", time.Time{}); err != nil {
		t.Fatal(err)
	}

	// Deleting one makes room.
	if err := be.DeleteAccessToken(ctx, user, tokens[len(tokens)-1].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := be.CreateAccessToken(ctx, user, "fits", time.Time{}); err != nil {
		t.Fatal(err)
	}
}
