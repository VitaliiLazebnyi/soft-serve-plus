package repo

import (
	"context"
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"
	gitm "github.com/aymanbagabas/git-module"
	"github.com/charmbracelet/soft-serve/git"
	"github.com/charmbracelet/soft-serve/pkg/ui/components/selector"
	"github.com/charmbracelet/soft-serve/pkg/ui/uitest"
)

// copyMsgs runs cmd and every command batched under it, and returns the
// CopyMsgs they produce.
func copyMsgs(cmd tea.Cmd) []CopyMsg {
	if cmd == nil {
		return nil
	}
	switch msg := cmd().(type) {
	case CopyMsg:
		return []CopyMsg{msg}
	case tea.BatchMsg:
		var msgs []CopyMsg
		for _, c := range msg {
			msgs = append(msgs, copyMsgs(c)...)
		}
		return msgs
	}
	return nil
}

// Pressing the copy key on the stash list copies the selected stash message
// once, and does nothing when there are no stashes.
func TestStashCopy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	copyKey := tea.KeyPressMsg{Code: 'c', Text: "c"}

	for _, tc := range []struct {
		name    string
		stashes StashListMsg
		want    int
	}{
		{name: "no stashes", stashes: StashListMsg{}, want: 0},
		{name: "one stash", stashes: StashListMsg{stashes: []*gitm.Stash{{Index: 0, Message: "WIP on main"}}}, want: 1},
		{name: "two stashes", stashes: StashListMsg{stashes: []*gitm.Stash{
			{Index: 0, Message: "WIP on main"},
			{Index: 1, Message: "older"},
		}}, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := NewStash(uitest.NewCommon(t, ctx, nil, nil))
			s.SetSize(80, 40)
			s.Init()
			s.Update(tc.stashes)

			cmd := s.Update(copyKey)
			msgs := copyMsgs(cmd)
			if len(msgs) != tc.want {
				t.Fatalf("copy produced %d CopyMsgs, want %d: %v", len(msgs), tc.want, msgs)
			}
			for _, msg := range msgs {
				if msg.Text != tc.stashes.stashes[0].Message {
					t.Errorf("copied %q, want %q", msg.Text, tc.stashes.stashes[0].Message)
				}
			}
		})
	}
}

// A patch arriving while no stash is selected renders without a title
// instead of panicking.
func TestStashPatchWithoutSelection(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := NewStash(uitest.NewCommon(t, ctx, nil, nil))
	s.SetSize(80, 40)
	s.Init()
	s.Update(StashListMsg{})
	updateRendered(s, StashPatchMsg{Diff: &git.Diff{}, patch: s.patch})
	if s.state != stashStatePatch {
		t.Fatalf("state = %v, want the patch view", s.state)
	}
}

// A patch whose message was already sent when the user went back must not
// open the patch view again.
func TestStashPatchAfterBackIsDropped(t *testing.T) {
	t.Parallel()
	s := NewStash(uitest.NewCommon(t, context.Background(), nil, nil))
	s.SetSize(80, 40)
	s.Init()
	s.Update(StashListMsg{stashes: []*gitm.Stash{{Index: 0, Message: "WIP on main"}}})
	items := s.list.Items()
	s.Update(selector.SelectMsg{IdentifiableItem: items[0].(selector.IdentifiableItem)})
	patch := s.patch
	s.Update(GoBackMsg{})
	updateRendered(s, StashPatchMsg{Diff: &git.Diff{}, patch: patch})
	if s.state != stashStateList || s.currentPatch.Diff != nil {
		t.Fatalf("state = %v after a patch that arrived after back, want the list", s.state)
	}
}

// A new ref does not list the stashes again, nor close an open patch or move
// the cursor: they belong to the repository. A load that the new generation
// drops, or a repository opened again, does list them.
func TestStashRefChangeKeepsListAndPatch(t *testing.T) {
	t.Parallel()
	s := NewStash(uitest.NewCommon(t, context.Background(), nil, nil))
	s.SetSize(80, 40)
	s.Update(RefMsg{gen: 1})
	s.Update(StashListMsg{stashes: []*gitm.Stash{
		{Index: 0, Message: "first"},
		{Index: 1, Message: "second"},
	}, gen: 1})
	s.list.Select(1)
	s.Update(selector.SelectMsg{IdentifiableItem: s.list.SelectedItem()})
	updateRendered(s, StashPatchMsg{Diff: &git.Diff{}, patch: s.patch, gen: 1})
	if s.state != stashStatePatch {
		t.Fatalf("state = %v, want the patch view", s.state)
	}

	if cmd := s.Update(RefMsg{gen: 2}); cmd != nil && len(runCmd(cmd)) != 0 {
		t.Fatal("a new ref listed the stashes again")
	}
	if s.state != stashStatePatch || s.currentPatch.Diff == nil || s.list.Index() != 1 || s.gen != 2 {
		t.Errorf("state %v, patch %v, cursor %d, gen %d: want the open patch, cursor 1, gen 2",
			s.state, s.currentPatch.Diff, s.list.Index(), s.gen)
	}

	// The repository opened again lists them.
	repo, _ := cmdTestRepo(t)
	s.Update(OpenedMsg(repo))
	findMsg[StashListMsg](t, runCmd(s.Update(RefMsg{gen: 3})))

	// A list still loading when the ref changes is requested again, for the
	// new generation.
	s.Update(RefMsg{gen: 4})
	if got := findMsg[StashListMsg](t, runCmd(s.Update(RefMsg{gen: 5}))); got.gen != 5 {
		t.Errorf("list of generation %d, want 5", got.gen)
	}
}

// A patch load does not make the next ref change list the stashes again,
// whether the user went back before the patch arrived or the ref changed
// while it loaded: only a list load in flight does.
func TestStashPatchLoadDoesNotRelist(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"back", "ref change"} {
		t.Run(tc, func(t *testing.T) {
			t.Parallel()
			s := NewStash(uitest.NewCommon(t, context.Background(), nil, nil))
			s.SetSize(80, 40)
			s.Update(RefMsg{gen: 1})
			s.Update(StashListMsg{stashes: []*gitm.Stash{
				{Index: 0, Message: "first"},
				{Index: 1, Message: "second"},
			}, gen: 1})
			s.list.Select(1)
			s.Update(selector.SelectMsg{IdentifiableItem: s.list.SelectedItem()})
			if tc == "back" {
				s.Update(GoBackMsg{})
				s.list.Select(1)
			}
			cmd := s.Update(RefMsg{gen: 2})
			for _, m := range runCmd(cmd) {
				if _, ok := m.(StashListMsg); ok {
					t.Fatalf("the ref change started a list load: %v", m)
				}
			}
			if s.list.Index() != 1 || s.state != stashStateList {
				t.Errorf("cursor %d, state %v: want cursor 1 on the list", s.list.Index(), s.state)
			}
		})
	}
}

// An empty repository leaves the loading view, which its zero state shows
// and nothing else would clear, and a later ref lists the stashes again.
func TestStashEmptyRepoLeavesLoading(t *testing.T) {
	t.Parallel()
	s := NewStash(uitest.NewCommon(t, context.Background(), nil, nil))
	s.SetSize(80, 40)
	if _, loading := s.Loading(); !loading {
		t.Fatal("a new stash pane is not loading")
	}
	s.Update(EmptyRepoMsg{})
	if _, loading := s.Loading(); loading {
		t.Fatal("the stash pane still loads in an empty repository")
	}
	if s.state != stashStateList || s.list.Index() != 0 {
		t.Fatalf("state %v, cursor %d: want the list at the top", s.state, s.list.Index())
	}
	s.Update(RefMsg{gen: 1})
	if _, loading := s.Loading(); !loading {
		t.Fatal("a ref did not list the stashes again")
	}
}

// A failed list load is requested again with the next ref, and a failed
// patch load is not.
func TestStashErrorRetries(t *testing.T) {
	t.Parallel()
	newStash := func(t *testing.T) *Stash {
		s := NewStash(uitest.NewCommon(t, context.Background(), nil, nil))
		s.SetSize(80, 40)
		return s
	}
	t.Run("list", func(t *testing.T) {
		t.Parallel()
		s := newStash(t)
		s.Update(RefMsg{gen: 1})
		s.Update(errorMsg{err: errors.New("list failed"), to: paneStash})
		findMsg[StashListMsg](t, runCmd(s.Update(RefMsg{gen: 2})))
	})
	t.Run("patch", func(t *testing.T) {
		t.Parallel()
		s := newStash(t)
		s.Update(RefMsg{gen: 1})
		s.Update(StashListMsg{stashes: []*gitm.Stash{{Index: 0, Message: "first"}}, gen: 1})
		s.Update(selector.SelectMsg{IdentifiableItem: s.list.SelectedItem()})
		s.Update(errorMsg{err: errors.New("patch failed"), to: paneStash})
		for _, m := range runCmd(s.Update(RefMsg{gen: 2})) {
			if _, ok := m.(StashListMsg); ok {
				t.Fatalf("a patch error made the ref change list the stashes: %v", m)
			}
		}
	})
}
