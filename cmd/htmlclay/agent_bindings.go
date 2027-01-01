package main

import (
	"context"
	"errors"

	"github.com/panphora/htmlclay/internal/agentlane"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/sessionbind"
	"github.com/panphora/htmlclay/internal/tier"
)

// PutBinding links one reachable document to an agent session. A download, an
// installed app or a shared folder is refused: the session would otherwise act
// for a file the person did not vouch for.
func (h agentHost) PutBinding(ctx context.Context, req agentlane.SessionBinding) (agentlane.SessionBinding, error) {
	a := h.a
	if err := ctx.Err(); err != nil {
		return agentlane.SessionBinding{}, err
	}
	path := canonicalPath(req.Path)
	if _, err := a.ResolveDocument(path); err != nil {
		return agentlane.SessionBinding{}, agentlane.ErrNotReachable
	}
	if a.isInstalledAppDocument(path) || a.sharedOn(path) {
		return agentlane.SessionBinding{}, agentlane.ErrBindingRefused
	}
	owner, mark, err := appPageGateHost{a: a}.DecideOwner(path)
	if err != nil {
		return agentlane.SessionBinding{}, agentlane.ErrBindingRefused
	}
	if owner != htmlfileapps.OwnerYours {
		return agentlane.SessionBinding{}, agentlane.ErrBindingRefused
	}
	stored, err := a.sessionBindings().Put(sessionbind.Binding{
		Path:     path,
		Kind:     req.Kind,
		Session:  req.Session,
		Cwd:      req.Cwd,
		Name:     req.Name,
		OnNotify: req.OnNotify,
		Source:   "agent-lane",
		Mark:     mark,
	})
	if err != nil {
		return agentlane.SessionBinding{}, bindingStoreError(err)
	}
	// Record path-only trust (never code-wide trust) if the file is not already
	// path-trusted, matching `hyperclay session bind` so newly generated pages do
	// not trigger the Unknown HTML file warning when Developer Mode is off.
	if store := a.tierStore(); store != nil {
		if _, trusted := store.PathTrust(closedPath(path)); !trusted {
			_ = a.recordMadeDocument(path, tier.HowCommand)
		}
	}
	return sessionBinding(stored), nil
}

// GetBinding answers the link a file has.
func (h agentHost) GetBinding(ctx context.Context, path string) (agentlane.SessionBinding, bool, error) {
	if err := ctx.Err(); err != nil {
		return agentlane.SessionBinding{}, false, err
	}
	b, ok := h.a.sessionBindings().ForPath(canonicalPath(path))
	if !ok {
		return agentlane.SessionBinding{}, false, nil
	}
	return sessionBinding(b), true, nil
}

// agentSessionBound reports whether a live agent session is bound to document.
func (a *app) agentSessionBound(document string) bool {
	_, ok := a.sessionBindings().ForPath(canonicalPath(document))
	return ok
}

// DeleteBinding forgets one link.
func (h agentHost) DeleteBinding(ctx context.Context, id string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return h.a.sessionBindings().Delete(id)
}

func sessionBinding(b sessionbind.Binding) agentlane.SessionBinding {
	return agentlane.SessionBinding{
		ID:        b.ID,
		Path:      b.Path,
		Kind:      b.Kind,
		Session:   b.Session,
		Cwd:       b.Cwd,
		Name:      b.Name,
		OnNotify:  b.OnNotify,
		Source:    b.Source,
		CreatedAt: b.CreatedAt,
	}
}

// bindingStoreError names a store refusal the way the lane answers it.
func bindingStoreError(err error) error {
	if errors.Is(err, sessionbind.ErrInvalid) {
		return agentlane.ErrInvalidBinding
	}
	return err
}

var _ agentlane.BindingHost = agentHost{}
